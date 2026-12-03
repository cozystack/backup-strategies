#!/usr/bin/env bats
# Every strategy chart ships the strategy.backups.cozystack.io CRD of its kind
# as an ordinary template in the same release as its default Strategy CRs. Helm
# maps every document of a release through the RESTMapper before it applies
# any, so one Strategy CR whose CRD is not served yet fails the whole release
# with "no matches for kind" and applies nothing, the CRD included. That happens
# on the upgrade that first ships a kind, and on the first render of an
# external-S3 install, where the bucket gate is already open. Every default
# Strategy must therefore also gate on its CRD being established (the
# crdEstablished helper).
#
# helm-unittest can only pin the templates someone remembered to list. These
# cases discover the charts and their templates from the tree and the render
# itself, so a new chart, or a new strategy-*-default.yaml without the CRD
# gate, fails here without anyone touching a test.
#
# Harness compatibility note: CI runs this file under Bats through
# `make bats-unit-tests`. It avoids `run`, `$status`, `$output`, `skip`, and
# setup()/teardown(). Paths stay repo-root-relative.
#
# Run with: bats hack/backupstrategy-crd-gate.bats

load test_helper

# The base chart, which ships the Job kind and no default Strategy, and one
# chart per strategy kind.
BASE_CHART=packages/system/backupstrategy-controller
STRATEGY_API='strategy.backups.cozystack.io/'

charts() {
  echo "$BASE_CHART"
  for c in packages/system/backup-strategy-*; do
    if [ -f "$c/Chart.yaml" ]; then
      echo "$c"
    fi
  done
}

# Render chart $1 into $2, one file per template, with the remaining arguments
# passed to helm. --output-dir is what names the offending template.
render() {
  chart=$1; out=$2; shift 2
  helm template t "$chart" -n cozy-backup-controller "$@" --output-dir "$out" >/dev/null
}

# Every Strategy CR in the render under $1, one "<template> <kind>/<name>" line
# each.
strategy_crs() {
  find "$1" -name '*.yaml' | sort | while read -r f; do
    yq eval-all "select(.apiVersion // \"\" | test(\"^${STRATEGY_API}\")) | .kind + \"/\" + .metadata.name" "$f" \
      | sed "s#^#$(basename "$f") #"
  done
}

@test "the chart list holds the base chart and the strategy charts" {
  n=$(charts | wc -l)
  if [ "$n" -lt 10 ]; then
    echo "only $n charts found; the cases below would check next to nothing" >&2
    charts >&2
    false
  fi
}

@test "no Strategy CR renders while no strategy CRD is established, for any template" {
  tmp=$(mktemp -d)
  : > "$tmp/gated.txt"
  : > "$tmp/open.txt"
  missing=""

  for chart in $(charts); do
    name=$(basename "$chart")

    # provisionBucket=false resolves the bucket name from values, so every
    # bucket gate is open, while the render has no apiserver and every CRD
    # lookup answers "absent": the state of an upgrade that ships a new kind,
    # and of the first external-S3 install.
    render "$chart" "$tmp/$name/gated" \
      --set backupStorage.provisionBucket=false \
      --set backupStorage.bucketName=ext-bucket
    strategy_crs "$tmp/$name/gated" | sed "s#^#$name/#" >> "$tmp/gated.txt"

    # Positive control: the same render with only the CRD gate opened (the
    # offline bucketNameOverride short-circuits it) must produce the chart's
    # Strategy CRs, or the assertion on the render above would hold for an
    # empty one.
    render "$chart" "$tmp/$name/open" \
      --set backupStorage.provisionBucket=false \
      --set backupStorage.bucketName=ext-bucket \
      --set backupStorage.bucketNameOverride=ext-bucket
    strategy_crs "$tmp/$name/open" > "$tmp/$name/open.txt"
    sed "s#^#$name/#" "$tmp/$name/open.txt" >> "$tmp/open.txt"

    # A strategy template that renders nothing by default (behind an opt-in
    # value) would pass the first check without its gate ever being exercised.
    # Every one of them has to show up in its chart's control render; one that
    # is off by default needs its switch added to both renders above.
    for f in "$chart"/templates/strategy-*.yaml; do
      [ -f "$f" ] || continue
      f=$(basename "$f")
      if ! grep -q "^$f " "$tmp/$name/open.txt"; then
        missing="$missing $name/$f"
      fi
    done
  done

  if [ -s "$tmp/gated.txt" ]; then
    echo "Strategy CRs rendered without an established CRD (missing crdEstablished gate):" >&2
    cat "$tmp/gated.txt" >&2
    false
  fi
  if [ ! -s "$tmp/open.txt" ]; then
    echo "control renders produced no Strategy CR; the check above proves nothing" >&2
    false
  fi
  if [ -n "$missing" ]; then
    echo "strategy templates absent from the control render, so unchecked:$missing" >&2
    false
  fi

  rm -rf "$tmp"
}

@test "every rendered Strategy CR gates on the CRD its own chart ships for its kind" {
  tmp=$(mktemp -d)
  : > "$tmp/all.txt"
  bad=""

  for chart in $(charts); do
    name=$(basename "$chart")
    mkdir -p "$tmp/$name"

    # kind -> CRD name, from the CRDs this chart actually renders.
    for f in "$chart"/definitions/*.yaml; do
      yq eval '.spec.names.kind + " " + .metadata.name' "$f"
    done > "$tmp/$name/crds.txt"
    if [ ! -s "$tmp/$name/crds.txt" ]; then
      echo "no CRDs read from $chart/definitions" >&2
      false
    fi

    render "$chart" "$tmp/$name/open" \
      --set backupStorage.bucketNameOverride=ext-bucket
    strategy_crs "$tmp/$name/open" > "$tmp/$name/open.txt"
    cat "$tmp/$name/open.txt" >> "$tmp/all.txt"

    # The gate passes on any established CRD it is given, so a gate naming the
    # wrong CRD (a typo, a copied sibling) leaves the CR out of every live
    # render while the case above stays green. The name has to be the one
    # serving the kind, and the CRD has to come from the same release: a CR
    # whose CRD another chart ships is ordered by nothing.
    while read -r tpl obj; do
      kind=${obj%%/*}
      crd=$(awk -v k="$kind" '$1 == k { print $2 }' "$tmp/$name/crds.txt")
      if [ -z "$crd" ]; then
        bad="$bad
$name/$tpl: $obj has no CRD in $chart/definitions"
        continue
      fi
      if ! grep -qF "\"crd\" \"$crd\"" "$chart/templates/$tpl"; then
        bad="$bad
$name/$tpl: $obj does not gate on crdEstablished for $crd"
      fi
    done < "$tmp/$name/open.txt"
  done

  if [ ! -s "$tmp/all.txt" ]; then
    echo "renders produced no Strategy CR; nothing was checked" >&2
    false
  fi
  if [ -n "$bad" ]; then
    echo "Strategy CR templates with a wrong or missing CRD gate:$bad" >&2
    false
  fi

  rm -rf "$tmp"
}

# A controller's DefaultObjectsGate tells an object rendered with a stale S3
# endpoint (publishing.host changed after the render) by the
# backups.cozystack.io/endpoint annotation, because the endpoint itself sits at
# a different path in every kind. An object a chart renders without it counts
# as stale on every check, so a new template that forgets it would force its
# release every MinForceInterval forever. A Snapshot writes nothing to the
# bucket, so it has no endpoint to render and the gate never compares one.
@test "every rendered Strategy CR and the Velero BSL carry the rendered endpoint annotation" {
  tmp=$(mktemp -d)
  : > "$tmp/objs.txt"

  for chart in $(charts); do
    name=$(basename "$chart")
    render "$chart" "$tmp/$name" \
      --set backupStorage.bucketNameOverride=ext-bucket \
      --set backupStorage.endpoint=https://s3.example.org

    find "$tmp/$name" -name '*.yaml' | sort | while read -r f; do
      yq eval-all "select(((.apiVersion // \"\" | test(\"^${STRATEGY_API}\")) and .kind != \"Snapshot\") or .kind == \"BackupStorageLocation\") | .kind + \"/\" + .metadata.name + \" \" + (.metadata.annotations[\"backups.cozystack.io/endpoint\"] // \"<none>\")" "$f" \
        | sed "s#^#$name/$(basename "$f") #"
    done >> "$tmp/objs.txt"
  done

  if ! grep -q " BackupStorageLocation/" "$tmp/objs.txt"; then
    echo "renders produced no BSL; nothing was checked for it" >&2
    false
  fi
  if ! grep -q " CNPG/" "$tmp/objs.txt"; then
    echo "renders produced no Strategy CR; nothing was checked" >&2
    false
  fi
  bad=$(awk '$3 != "https://s3.example.org"' "$tmp/objs.txt")
  if [ -n "$bad" ]; then
    echo "objects without the rendered endpoint in backups.cozystack.io/endpoint:" >&2
    echo "$bad" >&2
    false
  fi

  rm -rf "$tmp"
}
