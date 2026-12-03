#!/bin/sh
# Replaces the backup strategy controller a Cozystack release ships with the
# charts of this repository, the way an upgrade does: hand the objects of the
# single release over, point the backup PackageSources at this repository's
# artifact, and add a Package per strategy. Run it against a cluster with
# Cozystack installed.
#
#   STRATEGIES_URL   OCI URL of the packages artifact
#   STRATEGIES_TAG   tag of the artifact to install
#   KUBECTL          kubectl command, with the context to use (default: kubectl)
set -eu

: "${STRATEGIES_URL:?set STRATEGIES_URL to the OCI URL of the packages artifact}"
: "${STRATEGIES_TAG:?set STRATEGIES_TAG to the artifact tag to install}"
KUBECTL=${KUBECTL:-kubectl}
export KUBECTL
NAMESPACE=cozy-backup-controller
root=$(cd "$(dirname "$0")/.." && pwd)
sources="${root}/packages/core/platform/sources"

sh "${root}/hack/handover-strategy-releases.sh"

${KUBECTL} apply --filename=- <<MANIFEST
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: cozystack-backup-strategies
  namespace: cozy-system
spec:
  interval: 5m0s
  url: ${STRATEGIES_URL}
  ref:
    tag: ${STRATEGIES_TAG}
MANIFEST

${KUBECTL} apply --filename="${sources}"

releases=""
for source in "${sources}"/*.yaml; do
  name=$(yq '.metadata.name' "${source}")
  releases="${releases} ${name#cozystack.}"
  ${KUBECTL} apply --filename=- <<MANIFEST
apiVersion: cozystack.io/v1alpha1
kind: Package
metadata:
  name: ${name}
spec:
  variant: default
MANIFEST
done

# A HelmRelease that never appears means its Package is waiting on a
# dependency, and one that never turns Ready names the reason in its status:
# both are printed before the wait gives up.
for release in ${releases}; do
  if ! ${KUBECTL} --namespace="${NAMESPACE}" wait "helmrelease/${release}" --for=create --timeout=10m; then
    ${KUBECTL} get "package/cozystack.${release}" --output=yaml || true
    exit 1
  fi
done
for release in ${releases}; do
  if ! ${KUBECTL} --namespace="${NAMESPACE}" wait "helmrelease/${release}" --for=condition=Ready --timeout=15m; then
    ${KUBECTL} --namespace="${NAMESPACE}" describe "helmrelease/${release}" || true
    exit 1
  fi
done

# The base release was upgraded in place; its Deployment must be the new
# controller, not a leftover of the single one.
${KUBECTL} --namespace="${NAMESPACE}" rollout status deployment/backupstrategy-controller --timeout=5m
args=$(${KUBECTL} --namespace="${NAMESPACE}" get deployment backupstrategy-controller \
  --output=jsonpath='{.spec.template.spec.containers[0].args}')
case "${args}" in
  *--strategies=Job*) ;;
  *)
    echo "backupstrategy-controller still runs every driver: ${args}" >&2
    exit 1
    ;;
esac
for release in ${releases}; do
  ${KUBECTL} --namespace="${NAMESPACE}" rollout status "deployment/${release}" --timeout=5m
done
