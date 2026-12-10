VERSION=0000.00
VERSION_VAR=go.qbee.io/agent/app.Version
COMMIT_VAR=go.qbee.io/agent/app.Commit
COMMIT=$(shell git describe --always --dirty --abbrev=0)
GOOS=linux
GOARCH=amd64

build:
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build \
		-ldflags "-s -w -X $(VERSION_VAR)=$(VERSION) -X $(COMMIT_VAR)=$(COMMIT)" \
		-trimpath \
		-o bin/qbee-agent main.go

auto-build:
	inotifywait -e close_write,moved_to,create -r -q -m app/ | while read line; do $(MAKE) build; done

docker-image:
	docker build -t debian:qbee \
		--build-arg version=2023.01 \
		.
	docker build -t rhel:qbee \
		--build-arg version=2023.01 \
		-f Dockerfile.rhel9 .

	docker build -t openwrt:qbee \
		--build-arg version=2023.01 \
		-f Dockerfile.openwrt .

	docker build -t rauc:qbee \
		--build-arg version=2023.01 \
		-f Dockerfile.rauc .

test-src:
	go test ./app/...

lint:
	docker run --rm -v $(shell pwd):/app -w /app golangci/golangci-lint:v1.55.2 golangci-lint run

THIRDPARTY-LICENSES.md: thirdparty-licenses.md.template go.sum
	rm -rf ./licenses/
	docker run --rm -v $(shell pwd):/app -w /app golang:1.26 \
		go run github.com/google/go-licenses/v2@latest report ./... \
		--ignore go.qbee.io/agent \
		--template thirdparty-licenses.md.template > THIRDPARTY-LICENSES.md

# Release: tag origin/main and push only that tag.
#   make release                  next free tag, starting at the current ISO week
#   make release TAG=<tag>        use exactly this tag (YYYY.WW)
#   make release DRY_RUN=1        show the tag and commit, change nothing
.PHONY: release
release: export REL_TAG = $(TAG)
release: export REL_DRY_RUN = $(DRY_RUN)
release:
	@$(SHELL) -c "$$RELEASE_SCRIPT"

define RELEASE_SCRIPT
set -eu

# Print the tag for ISO year $$1 and ISO week $$2 (week without leading zero).
fmt() {
  printf '%s.%02d\n' "$$1" "$$2"
}

# Check the tag format.
valid() {
  printf '%s\n' "$$1" | grep -Eq '^20[0-9]{2}\.(0[1-9]|[1-4][0-9]|5[0-3])$$'
}

# Print 53 when the ISO year $$1 has 53 weeks (December 28 is always in the last week), else 52.
weeks_in_year() {
  if date -d 2000-01-01 +%V >/dev/null 2>&1; then
    last=$$(date -d "$$1-12-28" +%V)
  else
    last=$$(date -j -f %Y-%m-%d "$$1-12-28" +%V)
  fi
  if [ "$$last" = 53 ]; then echo 53; else echo 52; fi
}

git fetch --quiet origin +refs/heads/main:refs/remotes/origin/main
raw=$$(git ls-remote --tags origin)
remote_tags=$$(printf '%s\n' "$$raw" | sed 's|.*refs/tags/||; s|\^{}$$||')
local_tags=$$(git tag)

# A tag is taken when it exists on the remote or locally.
taken() {
  printf '%s\n%s\n' "$$remote_tags" "$$local_tags" | grep -Fxq -- "$$1"
}

# Anything other than 1 is refused, so that a typo never starts a release.
case "$$REL_DRY_RUN" in
  ""|1) ;;
  *) echo "Error: DRY_RUN must be 1, got '$$REL_DRY_RUN'" >&2; exit 1 ;;
esac

if [ -n "$$REL_TAG" ]; then
  tag=$$REL_TAG
  valid "$$tag" || { echo "Error: '$$tag' is not a valid tag, expected YYYY.WW" >&2; exit 1; }
  if printf '%s\n' "$$remote_tags" | grep -Fxq -- "$$tag"; then
    echo "Error: tag $$tag already exists on origin" >&2; exit 1
  fi
  if taken "$$tag"; then
    echo "Error: tag $$tag exists only in this clone, remove it with: git tag -d $$tag" >&2; exit 1
  fi
else
  now=$$(date "+%G %V")
  year=$${now% *}
  week=$${now#* }
  week=$${week#0}
  tag=$$(fmt "$$year" "$$week")
  # Move to the next ISO week until the tag is free.
  while taken "$$tag"; do
    week=$$((week + 1))
    if [ "$$week" -gt "$$(weeks_in_year "$$year")" ]; then
      year=$$((year + 1))
      week=1
    fi
    tag=$$(fmt "$$year" "$$week")
  done
fi

sha=$$(git rev-parse --verify origin/main)
short=$$(git show -s --format='%h %s' "$$sha")

if [ "$$REL_DRY_RUN" = 1 ]; then
  echo "Dry run: would tag $$tag on origin/main ($$short)"
  exit 0
fi

# A pushed tag starts the release, so ask first.
printf 'Push tag %s on origin/main (%s)? [y/N] ' "$$tag" "$$short"
read -r answer || answer=
case "$$answer" in
  y|Y) ;;
  *) echo "Aborted, nothing was tagged." >&2; exit 1 ;;
esac

git tag "$$tag" "$$sha"
if ! git push --no-follow-tags origin "refs/tags/$$tag"; then
  git tag -d "$$tag" >/dev/null
  echo "Error: could not push tag $$tag" >&2
  exit 1
fi
echo "Pushed tag $$tag on origin/main ($$short)"
endef
export RELEASE_SCRIPT
