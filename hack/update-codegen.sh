#!/usr/bin/env bash
# Regenerates the deepcopy functions and the strategy CRDs. Each CRD goes to
# the chart whose values name its resource under strategy.resource, so adding
# a strategy kind needs a chart before this script can place its CRD.
set -o errexit
set -o nounset
set -o pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

CONTROLLER_GEN="go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.16.4"
GROUP=strategy.backups.cozystack.io

tmp=$(mktemp -d)
trap 'rm -rf "${tmp}"' EXIT

${CONTROLLER_GEN} object:headerFile="hack/boilerplate.go.txt" paths="./api/..."
${CONTROLLER_GEN} crd paths="./api/..." output:crd:artifacts:config="${tmp}"

for values in packages/system/*/values.yaml; do
  resource=$(yq '.strategy.resource // ""' "${values}")
  [ -n "${resource}" ] || continue
  crd="${tmp}/${GROUP}_${resource}.yaml"
  if [ ! -f "${crd}" ]; then
    echo "no generated CRD for resource ${resource} named by ${values}" >&2
    exit 1
  fi
  mv "${crd}" "$(dirname "${values}")/definitions/"
done

leftover=$(find "${tmp}" -name '*.yaml')
if [ -n "${leftover}" ]; then
  echo "generated CRDs that no chart claims:" >&2
  echo "${leftover}" >&2
  exit 1
fi
