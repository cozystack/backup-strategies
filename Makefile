REGISTRY ?= ghcr.io/cozystack/backup-strategies
TAG ?= dev
# Further tags every image and the packages artifact are pushed under.
EXTRA_TAGS ?=
PUSH ?= 0
PLATFORM ?= linux/amd64
# The build box is shared: keep test and build parallelism low.
JOBS ?= 4

SOURCE_URL := https://github.com/cozystack/backup-strategies
CHARTS := $(sort $(dir $(wildcard packages/system/*/Chart.yaml)))
BATS_FILES := $(wildcard hack/*.bats)
IMAGES := packages/system/backupstrategy-controller/images/backupstrategy-controller
HTTP_CLIENT := packages/system/backup-strategy-altinity/images/backup-http-client
REDIS_BACKUP := packages/system/backup-strategy-redis/images/redis-backup
KUBERNETES_BACKUP := packages/system/backup-strategy-kubernetes/images/kubernetes-backup

.PHONY: generate vet test helm-unit-tests bats-unit-tests unit-tests images packages \
	image-backupstrategy-controller image-backup-http-client image-redis-backup image-kubernetes-backup

generate:
	hack/update-codegen.sh

vet:
	go vet ./...

test:
	GOMAXPROCS=$(JOBS) go test -p $(JOBS) ./...

helm-unit-tests:
	@set -e; for chart in $(CHARTS); do \
		if [ -d "$$chart/tests" ]; then echo "== $$chart"; helm unittest "$$chart"; fi; \
	done

bats-unit-tests:
	bats $(BATS_FILES)

unit-tests: vet test helm-unit-tests bats-unit-tests

# build-image builds image $(1) from the Dockerfile in directory $(2) with
# build context $(3). With PUSH=1 it leaves the pushed digest in
# _out/$(1).digest.
define build-image
	mkdir -p _out
	docker buildx build --file $(2)/Dockerfile $(3) \
		--platform $(PLATFORM) \
		--label org.opencontainers.image.source=$(SOURCE_URL) \
		$(foreach t,$(TAG) $(EXTRA_TAGS),--tag $(REGISTRY)/$(1):$(t)) \
		--metadata-file _out/$(1).json \
		$(if $(filter 1,$(PUSH)),--push,)
	$(if $(filter 1,$(PUSH)),yq --exit-status '."containerimage.digest"' _out/$(1).json > _out/$(1).digest,)
endef

# stamp writes "$(REGISTRY)/$(1):$(TAG)@<digest>" into key $(2) of the values
# files $(3). Only a pushed image has a digest to pin.
define stamp
	$(if $(filter 1,$(PUSH)),for f in $(3); do \
		IMAGE="$(REGISTRY)/$(1):$(TAG)@$$(cat _out/$(1).digest)" yq --inplace '$(2) = strenv(IMAGE)' "$$f"; \
	done,)
endef

# The stamping recipes edit values files in place, so the image targets must
# not run in parallel with each other.
.NOTPARALLEL:

images: image-backupstrategy-controller image-backup-http-client image-redis-backup image-kubernetes-backup

image-backupstrategy-controller:
	$(call build-image,backupstrategy-controller,$(IMAGES),.)
	$(call stamp,backupstrategy-controller,.backupStrategyController.image,$(addsuffix values.yaml,$(CHARTS)))

image-backup-http-client:
	$(call build-image,backup-http-client,$(HTTP_CLIENT),$(HTTP_CLIENT))
	$(call stamp,backup-http-client,.backupStrategyController.chBackupClientImage,packages/system/backup-strategy-altinity/values.yaml)
	$(call stamp,backup-http-client,.backupStrategyController.rabbitmqBackupClientImage,packages/system/backup-strategy-rabbitmq/values.yaml)

image-redis-backup:
	$(call build-image,redis-backup,$(REDIS_BACKUP),$(REDIS_BACKUP))
	$(call stamp,redis-backup,.backupStrategyController.redisBackupClientImage,packages/system/backup-strategy-redis/values.yaml)

image-kubernetes-backup:
	$(call build-image,kubernetes-backup,$(KUBERNETES_BACKUP),$(KUBERNETES_BACKUP))
	$(call stamp,kubernetes-backup,.backupStrategyController.kubernetesBackupClientImage,packages/system/backup-strategy-kubernetes/values.yaml)

# packages publishes the charts and their PackageSources as one OCI artifact
# in the layout the Cozystack operator reads. Run it after `images`, so the
# values it ships carry the digests of the images just pushed.
packages:
	@test "$(PUSH)" = 1 || { echo "packages only publishes: run it with PUSH=1" >&2; exit 1; }
	mkdir -p _out
	set -e; for t in $(TAG) $(EXTRA_TAGS); do \
		flux push artifact oci://$(REGISTRY)/packages:$$t \
			--path=packages \
			--ignore-paths='**/images/**,**/tests/**,**/Makefile' \
			--source=$(SOURCE_URL) \
			--revision="$$(git rev-parse --abbrev-ref HEAD)@sha1:$$(git rev-parse HEAD)" \
			2>&1 | tee _out/packages.log; \
	done
	awk -F @ '/artifact successfully pushed/ {print $$2}' _out/packages.log | tail -1 > _out/packages.digest
	test -s _out/packages.digest
