#!/usr/bin/env bash
# Tag selection and checks for .github/workflows/release.yml.
#
#   release-ci-tag.sh resolve        pick the release tag, check it, check out
#                                    its commit and check the app version
#   release-ci-tag.sh verify-remote  check the tag on origin still names the
#                                    commit built, before publishing
#
# Inputs come from the environment only, never from workflow expressions
# expanded into a script:
#   EVENT_NAME      "push" or "workflow_dispatch"
#   REF_TYPE        github.ref_type of a push ("tag")
#   REF_NAME        github.ref_name of a push (the pushed tag)
#   INPUT_TAG       the manual run's tag input, may be empty
#   RELEASE_TAG     verify-remote, and resolve when set: the tag already chosen
#   RELEASE_COMMIT  verify-remote, and resolve when set: the commit it named
#   REMOTE          remote to check against (default origin)
#   GITHUB_OUTPUT   file receiving tag=, version= and commit=
set -euo pipefail

# A release tag: v, a version, an optional prerelease of dot-separated
# alphanumerics. Nothing else reaches git or the shell.
readonly TAG_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$'
readonly STABLE_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
REMOTE="${REMOTE:-origin}"

die() {
	echo "release-ci-tag: $*" >&2
	exit 1
}

valid_tag() {
	[[ ${#1} -le 64 && "$1" =~ $TAG_RE ]]
}

# tag_commit TAG: the commit refs/tags/TAG names, or nothing for a missing
# tag (a branch of the same name does not count).
tag_commit() {
	git rev-parse --verify --quiet "refs/tags/$1^{commit}" || true
}

# remote_tag_commit TAG: the commit TAG names on REMOTE, peeled.
remote_tag_commit() {
	local refs sha
	refs="$(git ls-remote --tags "$REMOTE" "refs/tags/$1" "refs/tags/$1^{}")" ||
		die "cannot list tags of remote $REMOTE"
	# An annotated tag lists its peeled commit as ^{}; a lightweight one
	# lists the commit itself.
	sha="$(awk -v ref="refs/tags/$1^{}" '$2 == ref { print $1 }' <<<"$refs")"
	if [[ -z "$sha" ]]; then
		sha="$(awk -v ref="refs/tags/$1" '$2 == ref { print $1 }' <<<"$refs")"
	fi
	printf '%s' "$sha"
}

# latest_stable_tag: the highest stable version tag in the repository.
latest_stable_tag() {
	local tag
	while IFS= read -r tag; do
		if [[ "$tag" =~ $STABLE_RE ]]; then
			printf '%s' "$tag"
			return 0
		fi
	done < <(git tag --list 'v*' --sort=-v:refname)
	return 0
}

# app_versions: the version in mygo.json and buildinfo.DefaultVersion.
manifest_version() {
	python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' mygo.json
}

default_version() {
	sed -n 's/^const DefaultVersion = "\([^"]*\)"$/\1/p' internal/buildinfo/buildinfo.go
}

resolve() {
	local tag source
	if [[ -n "${RELEASE_TAG:-}" ]]; then
		tag="$RELEASE_TAG"
		source="tag chosen earlier"
	else
		case "${EVENT_NAME:-}" in
		push)
			[[ "${REF_TYPE:-}" == "tag" ]] || die "a push release runs for tags only, not ${REF_TYPE:-?} ${REF_NAME:-?}"
			tag="${REF_NAME:-}"
			source="pushed tag"
			;;
		workflow_dispatch)
			if [[ -n "${INPUT_TAG:-}" ]]; then
				tag="$INPUT_TAG"
				source="manual input"
			else
				tag="$(latest_stable_tag)"
				[[ -n "$tag" ]] || die "no stable version tag to release"
				source="latest stable tag"
			fi
			;;
		*)
			die "unexpected event ${EVENT_NAME:-<none>}"
			;;
		esac
	fi
	valid_tag "$tag" || die "not a release tag (want vMAJOR.MINOR.PATCH[-PRERELEASE]): $(printf '%q' "$tag")"

	local commit
	commit="$(tag_commit "$tag")"
	[[ -n "$commit" ]] || die "refs/tags/$tag does not exist (a branch named $tag is not a release)"
	if [[ -n "${RELEASE_COMMIT:-}" && "$commit" != "$RELEASE_COMMIT" ]]; then
		die "$tag now names $commit, not $RELEASE_COMMIT chosen earlier"
	fi
	local remote
	remote="$(remote_tag_commit "$tag")"
	[[ -n "$remote" ]] || die "$tag is not on remote $REMOTE"
	[[ "$remote" == "$commit" ]] || die "$tag names $commit locally but $remote on $REMOTE"

	git -c advice.detachedHead=false checkout --quiet --detach "$commit"
	[[ "$(git rev-parse HEAD)" == "$commit" ]] || die "checkout of $commit failed"

	local version="${tag#v}" manifest default
	manifest="$(manifest_version)"
	default="$(default_version)"
	[[ "$manifest" == "$version" ]] || die "$tag builds app version $manifest (mygo.json), not $version"
	[[ "$default" == "$version" ]] || die "$tag builds DefaultVersion $default (internal/buildinfo), not $version"

	echo "release-ci-tag: $source $tag -> $commit, app version $version"
	if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
		{
			echo "tag=$tag"
			echo "version=$version"
			echo "commit=$commit"
		} >>"$GITHUB_OUTPUT"
	fi
}

verify_remote() {
	local tag="${RELEASE_TAG:-}" commit="${RELEASE_COMMIT:-}"
	valid_tag "$tag" || die "not a release tag: $(printf '%q' "$tag")"
	[[ "$commit" =~ ^[0-9a-f]{40}$ ]] || die "not a commit: $(printf '%q' "$commit")"
	[[ "$(git rev-parse HEAD)" == "$commit" ]] || die "the build is of $(git rev-parse HEAD), not $commit"
	local remote
	remote="$(remote_tag_commit "$tag")"
	[[ -n "$remote" ]] || die "$tag is not on remote $REMOTE; refusing to let the release create it"
	[[ "$remote" == "$commit" ]] || die "$tag on $REMOTE names $remote, not the built $commit"
	echo "release-ci-tag: $REMOTE has $tag at the built commit $commit"
}

case "${1:-}" in
resolve) resolve ;;
verify-remote) verify_remote ;;
*) die "usage: $0 resolve|verify-remote" ;;
esac
