# VERSION defaults to the Helm chart appVersion (no leading v).
VERSION ?= $(shell sed -n 's/^appVersion: *"\(.*\)"/\1/p' deploy/operator/Chart.yaml)
# Prereleases ship in the opt-in beta channel; stable stays the package default
# so existing 1.x installs are not auto-upgraded onto a beta.
CHANNELS ?= beta
DEFAULT_CHANNEL ?= stable
BUNDLE_METADATA_OPTS ?= --channels=$(CHANNELS) --default-channel=$(DEFAULT_CHANNEL)

IMAGE_TAG_BASE ?= us-docker.pkg.dev/wandb-production/public/wandb/operator
BUNDLE_IMG ?= $(IMAGE_TAG_BASE)-bundle:v$(VERSION)
# Root Makefile defaults IMG to controller:latest; use the public image unless overridden.
ifeq ($(origin IMG),file)
BUNDLE_CONTROLLER_IMG := $(IMAGE_TAG_BASE):$(VERSION)
else ifeq ($(IMG),controller:latest)
BUNDLE_CONTROLLER_IMG := $(IMAGE_TAG_BASE):$(VERSION)
else
BUNDLE_CONTROLLER_IMG := $(IMG)
endif

BUNDLE_GEN_FLAGS ?= -q --overwrite --version $(VERSION) --package wandb-operator $(BUNDLE_METADATA_OPTS)

# Floor, not a pin: OpenShift 4.19 is Kubernetes 1.32, the CSV minKubeVersion.
OPENSHIFT_VERSIONS ?= v4.19
# Empty: the beta channel has no predecessor. Set e.g. wandb-operator.v1.22.0
# when publishing to a channel that should upgrade from an earlier bundle.
BUNDLE_REPLACES ?=
BUNDLE_MATURITY ?= beta
COMMUNITY_BUNDLE_DIR ?= dist/community-operators/operators/wandb-operator/$(VERSION)
ifneq ($(strip $(BUNDLE_REPLACES)),)
BUNDLE_REPLACES_OPT := --replaces $(BUNDLE_REPLACES)
endif

# The manager, RBAC, webhooks and CRDs must all come from the same revision.
.PHONY: check-bundle-source
check-bundle-source:
ifdef BUNDLE_CRD_REF
	@echo "BUNDLE_CRD_REF is obsolete. Build from the release tag and use IMAGE_TAG_BASE for a mirror." >&2
	@exit 1
else ifeq ($(BUNDLE_CONTROLLER_IMG),$(IMAGE_TAG_BASE):$(VERSION))
	@release=$$(git rev-parse --verify --quiet "refs/tags/v$(VERSION)^{commit}") && \
		test "$$release" = "$$(git rev-parse HEAD)" || { \
		echo "Release bundles require tag v$(VERSION) at HEAD. See olm/docs/OLM_Bundle.md for historical rebuilds." >&2; \
		echo "For local builds, set IMG to an image built from this checkout." >&2; \
		exit 1; \
	}
	@changes=$$(git status --porcelain --untracked-files=normal -- config Makefile olm.mk deploy/operator/Chart.yaml hack/scripts/prepare-community-bundle.py); \
	if [ -n "$$changes" ]; then \
		echo "Release bundle inputs differ from v$(VERSION):" >&2; \
		echo "$$changes" >&2; \
		exit 1; \
	fi
else ifneq ($(filter $(IMAGE_TAG_BASE):2.%,$(BUNDLE_CONTROLLER_IMG)),)
	@echo "Release image $(BUNDLE_CONTROLLER_IMG) does not match bundle version $(VERSION)." >&2
	@exit 1
else
bundle: manifests
endif

.PHONY: bundle
bundle: check-bundle-source kustomize ## Generate bundle manifests and metadata, then validate generated files.
	@command -v operator-sdk >/dev/null 2>&1 || { \
		echo "Error: operator-sdk is required. Install it from https://sdk.operatorframework.io/docs/installation/"; \
		exit 1; \
	}
	@# Use the checked-in CSV. SDK scaffolding also advertises the unserved v1 conversion type.
	@# ./bundle is generated output. Start clean so metadata that an earlier
	@# bundle-community added does not carry over into a plain bundle.
	rm -rf bundle bundle.Dockerfile
	@# Keep the image override local to the bundle.
	@tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	cp -R config "$$tmp/config"; \
	(cd "$$tmp/config/manager" && $(KUSTOMIZE) edit set image controller=$(BUNDLE_CONTROLLER_IMG)); \
	$(KUSTOMIZE) build "$$tmp/config/manifests" | operator-sdk generate bundle $(BUNDLE_GEN_FLAGS)
	operator-sdk bundle validate ./bundle

.PHONY: bundle-community
bundle-community: bundle ## Stamp community-operators-prod metadata and stage the version directory.
	@command -v python3 >/dev/null 2>&1 || { echo "Error: python3 is required."; exit 1; }
	python3 hack/scripts/prepare-community-bundle.py \
		--bundle-dir ./bundle \
		--dependencies config/olm/community/dependencies.yaml \
		--openshift-versions $(OPENSHIFT_VERSIONS) \
		--maturity $(BUNDLE_MATURITY) \
		$(BUNDLE_REPLACES_OPT) \
		--container-image $(BUNDLE_CONTROLLER_IMG) \
		--stage-dir $(COMMUNITY_BUNDLE_DIR)
	operator-sdk bundle validate ./bundle

.PHONY: bundle-build
bundle-build: ## Build the bundle image.
	docker build -f bundle.Dockerfile -t $(BUNDLE_IMG) .

.PHONY: bundle-push
bundle-push: ## Push the bundle image.
	$(MAKE) docker-push IMG=$(BUNDLE_IMG)

.PHONY: opm
OPM = ./bin/opm
opm: ## Download opm locally if necessary.
ifeq (,$(wildcard $(OPM)))
ifeq (,$(shell which opm 2>/dev/null))
	@{ \
	set -e ;\
	mkdir -p $(dir $(OPM)) ;\
	OS=$(shell go env GOOS) && ARCH=$(shell go env GOARCH) && \
	curl -sSLo $(OPM) https://github.com/operator-framework/operator-registry/releases/download/v1.23.0/$${OS}-$${ARCH}-opm ;\
	chmod +x $(OPM) ;\
	}
else
OPM = $(shell which opm)
endif
endif

# A comma-separated list of bundle images (e.g. make catalog-build BUNDLE_IMGS=example.com/operator-bundle:v0.1.0,example.com/operator-bundle:v0.2.0).
# These images MUST exist in a registry and be pull-able.
BUNDLE_IMGS ?= $(BUNDLE_IMG)

# The image tag given to the resulting catalog image (e.g. make catalog-build CATALOG_IMG=example.com/operator-catalog:v0.2.0).
CATALOG_IMG ?= $(IMAGE_TAG_BASE)-catalog:v$(VERSION)

# Set CATALOG_BASE_IMG to an existing catalog image tag to add $BUNDLE_IMGS to that image.
ifneq ($(origin CATALOG_BASE_IMG), undefined)
FROM_INDEX_OPT := --from-index $(CATALOG_BASE_IMG)
endif

comma := ,

# Build a catalog image by adding bundle images to an empty catalog using the operator package manager tool, 'opm'.
# This recipe invokes 'opm' in 'semver' bundle add mode. For more information on add modes, see:
# https://github.com/operator-framework/community-operators/blob/7f1438c/docs/packaging-operator.md#updating-your-existing-operator
.PHONY: catalog-build
catalog-build: opm ## Build a catalog image.
# opm rejects a package whose default channel is missing from the catalog, and
# the default knobs put the bundle in `beta` with `stable` as the default.
ifeq ($(origin CATALOG_BASE_IMG), undefined)
ifeq ($(filter $(DEFAULT_CHANNEL),$(subst $(comma), ,$(CHANNELS))),)
	@echo "Error: DEFAULT_CHANNEL=$(DEFAULT_CHANNEL) is not one of CHANNELS=$(CHANNELS), so a catalog built from this bundle alone has no default channel."; \
	echo "Set CATALOG_BASE_IMG to a catalog that already has the '$(DEFAULT_CHANNEL)' channel, or for a standalone test catalog"; \
	echo "rebuild and push the bundle with DEFAULT_CHANNEL set to one of its channels and pass the same value here."; \
	exit 1
endif
endif
	$(OPM) index add --container-tool docker --mode semver --tag $(CATALOG_IMG) --bundles $(BUNDLE_IMGS) $(FROM_INDEX_OPT)

# Push the catalog image.
.PHONY: catalog-push
catalog-push: ## Push a catalog image.
	$(MAKE) docker-push IMG=$(CATALOG_IMG)
