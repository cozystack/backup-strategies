#!/usr/bin/env bats
# hack/handover-strategy-releases.sh runs once per cluster, as a migration,
# against objects whose loss is not recoverable: a CRD it fails to protect is
# deleted by the next Helm upgrade together with every Strategy object of its
# kind. These cases run the real script against a kubectl that serves a cluster
# described as files (hack/testdata/handover/kubectl) and assert on the calls
# that change it.

load test_helper

SCRIPT="$PWD/hack/handover-strategy-releases.sh"
GROUP=strategy.backups.cozystack.io

# cluster describes an installation of the single release: every strategy CRD
# and one default object owned by it, an administrator's own Strategy object,
# a CRD of the group no chart renders, and the class with one binding.
cluster() {
  FAKE_STATE=$(mktemp -d)
  export FAKE_STATE
  export KUBECTL="$PWD/hack/testdata/handover/kubectl"
  mkdir -p "$FAKE_STATE/owner" "$FAKE_STATE/objects"
  : > "$FAKE_STATE/calls"
  : > "$FAKE_STATE/release"
  echo '["--leader-elect","--zap-log-level=info"]' > "$FAKE_STATE/deployment-args"
  {
    for r in jobs cnpgs mariadbs veleroes widgets; do echo "$r.$GROUP"; done
    echo backupclasses.backups.cozystack.io
    echo backupstoragelocations.velero.io
  } > "$FAKE_STATE/crds"
  for r in jobs cnpgs mariadbs veleroes widgets; do
    echo backupstrategy-controller > "$FAKE_STATE/owner/customresourcedefinition__$r.$GROUP"
  done
  printf 'cozy-default-cnpg\nadmin-made\n' > "$FAKE_STATE/objects/cnpgs.$GROUP"
  echo backupstrategy-controller > "$FAKE_STATE/owner/cnpgs.${GROUP}__cozy-default-cnpg"
  echo backupstrategy-controller > "$FAKE_STATE/owner/backupstoragelocations.velero.io__cozy-default"
  echo backupstrategy-controller > "$FAKE_STATE/owner/backupclasses.backups.cozystack.io__cozy-default"
  echo '[{"application":{"kind":"Postgres"},"strategyRef":{"kind":"CNPG","name":"cozy-default-cnpg"}}]' \
    > "$FAKE_STATE/class-strategies"
}

handed_over() {
  grep -F -- "$1" "$FAKE_STATE/calls" | grep -F -- "meta.helm.sh/release-name=$2" | grep -F -q -- "helm.sh/resource-policy=keep"
}

@test "a cluster without the single release is left untouched" {
  cluster
  rm "$FAKE_STATE/release"
  sh "$SCRIPT"
  [ ! -s "$FAKE_STATE/calls" ]
}

@test "the single controller is stopped before anything is handed over" {
  cluster
  sh "$SCRIPT"
  [ "$(head -n 1 "$FAKE_STATE/calls")" = "delete deployment" ]
}

@test "a Deployment that already runs with --strategies is not stopped" {
  cluster
  echo '["--strategies=Job","--base-controller","--leader-elect"]' > "$FAKE_STATE/deployment-args"
  sh "$SCRIPT"
  if grep -q "delete deployment" "$FAKE_STATE/calls"; then
    echo "FAIL: the base controller was deleted"
    false
  fi
}

@test "each strategy CRD is kept and handed to the release of its kind" {
  cluster
  sh "$SCRIPT"
  handed_over "customresourcedefinition cnpgs.$GROUP" backup-strategy-cnpg
  handed_over "customresourcedefinition mariadbs.$GROUP" backup-strategy-mariadb
  handed_over "customresourcedefinition veleroes.$GROUP" backup-strategy-velero
}

@test "the Job strategy CRD stays in the release that has it" {
  cluster
  sh "$SCRIPT"
  if grep -F -q "jobs.$GROUP" "$FAKE_STATE/calls"; then
    echo "FAIL: the Job strategy CRD was re-owned"
    false
  fi
}

@test "a CRD of the group that no chart renders is left alone" {
  cluster
  sh "$SCRIPT"
  if grep -F -q "widgets.$GROUP" "$FAKE_STATE/calls"; then
    echo "FAIL: an unknown CRD was re-owned"
    false
  fi
}

@test "a default Strategy object follows its CRD, an administrator's does not" {
  cluster
  sh "$SCRIPT"
  handed_over "cnpgs.$GROUP/cozy-default-cnpg" backup-strategy-cnpg
  if grep -F -q "admin-made" "$FAKE_STATE/calls"; then
    echo "FAIL: an object the release does not own was re-owned"
    false
  fi
}

@test "the BackupStorageLocation is handed to the Velero strategy release, in its namespace" {
  cluster
  sh "$SCRIPT"
  handed_over "--namespace=cozy-velero backupstoragelocations.velero.io cozy-default" backup-strategy-velero
}

@test "the bindings of the class are copied into a transitional fragment" {
  cluster
  sh "$SCRIPT"
  [ "$(yq '.metadata.name' "$FAKE_STATE/applied")" = cozy-default-legacy ]
  [ "$(yq '.metadata.labels["backups.cozystack.io/class"]' "$FAKE_STATE/applied")" = cozy-default ]
  [ "$(yq '.metadata.annotations["backups.cozystack.io/transitional"]' "$FAKE_STATE/applied")" = true ]
  [ "$(yq '.spec.strategies[0].strategyRef.name' "$FAKE_STATE/applied")" = cozy-default-cnpg ]
}

@test "a class that already binds nothing is not copied over the fragment" {
  cluster
  echo '[]' > "$FAKE_STATE/class-strategies"
  sh "$SCRIPT"
  [ ! -e "$FAKE_STATE/applied" ]
}

@test "a second run hands over nothing that the first one did" {
  cluster
  sh "$SCRIPT"
  # The state after the first run: the controller is gone and the objects
  # name their new releases.
  rm "$FAKE_STATE/deployment-args"
  echo backup-strategy-cnpg > "$FAKE_STATE/owner/customresourcedefinition__cnpgs.$GROUP"
  echo backup-strategy-cnpg > "$FAKE_STATE/owner/cnpgs.${GROUP}__cozy-default-cnpg"
  : > "$FAKE_STATE/calls"
  sh "$SCRIPT"
  if grep -F -q "cnpgs.$GROUP" "$FAKE_STATE/calls"; then
    echo "FAIL: an object already handed over was annotated again"
    false
  fi
  if grep -q "delete deployment" "$FAKE_STATE/calls"; then
    echo "FAIL: a Deployment that does not exist was deleted"
    false
  fi
}

@test "a refused annotation fails the run" {
  cluster
  : > "$FAKE_STATE/fail-annotate"
  if sh "$SCRIPT"; then
    echo "FAIL: the script reported success with a CRD left unprotected"
    false
  fi
}

# Each read the script relies on, failed on its own. A failed read must stop
# the run rather than pass for an absent object and report success.
@test "a read the API server does not answer fails the run" {
  for read in \
    "get secrets" \
    "get deployment backupstrategy-controller" \
    "get customresourcedefinitions --output=name" \
    "get customresourcedefinition backupstoragelocations.velero.io" \
    "get customresourcedefinition backupclasses.backups.cozystack.io" \
    "jsonpath={.spec.strategies}" \
    "customresourcedefinition cnpgs.$GROUP --ignore-not-found" \
    "get cnpgs.$GROUP --output=name" \
    "backupstoragelocations.velero.io cozy-default --ignore-not-found"; do
    cluster
    printf '%s' "$read" > "$FAKE_STATE/fail-read"
    run sh "$SCRIPT"
    if [ "$status" -eq 0 ]; then
      echo "FAIL: a failed '$read' still ended the run with success: $output"
      false
    fi
    case "$output" in
      *"handover complete"*) echo "FAIL: a failed '$read' reported completion"; false ;;
    esac
  done
}
