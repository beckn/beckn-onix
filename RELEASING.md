# Releasing Beckn-ONIX

This document says what each kind of release may contain, how a fix reaches an older release line, and how a release is made. [SECURITY.md](SECURITY.md) lists the supported lines and their end dates.

## What a version number promises

Versions follow `MAJOR.MINOR.PATCH`.

- **A patch release** (1.9.5 to 1.9.6) contains fixes only. It adds no feature, and removes or renames no field, code or setting. The only behaviour it changes is the behaviour each fix corrects, and its release notes say what each fix changes for a caller or an operator. It is meant to be a drop-in upgrade: change the image tag and restart.
- **A security fix** in a patch release may also add an optional setting, or refuse what the vulnerability allowed. The release notes list both under "Configuration changes" and "Upgrade notes".
- **A minor release** (1.9 to 1.10) can add features and change behaviour you depend on. Every such change is listed under "Breaking changes" in its release notes, and is posted in [Discussions (Announcements)](https://github.com/beckn/beckn-onix/discussions/categories/announcements) before the release.

## Branches

- `main` holds the next minor release. Every change lands here first, except a regression that exists only on an older line (see below).
- `release/X.Y` holds an older line that still receives patch releases, for example `release/1.9`. Patch releases for that line (v1.9.6, v1.9.7 and so on) are tagged on it.

## What is copied to an older line

A fix is copied (backported) to a supported older line when it is one of these:

1. a security fix;
2. a fix for lost or corrupted data, or for wrong signed output;
3. a fix for a regression introduced by an earlier patch release of that line;
4. a fix for a crash, or for a valid request being refused, that has no workaround.

It must also:

- be merged to `main` first, so the fix cannot go missing from the next minor release. The one exception is a regression that exists only on the older line, for example from resolving a cherry-pick conflict: it is fixed on that line directly;
- be small, and bring its test with it;
- add no configuration setting and no dependency upgrade, unless it is a security fix that needs one, or the upgrade is itself the fix.

Features, refactors and renamed or removed fields, codes or settings are never copied to an older line.

**One file reaches every line without a release.** At startup the adapter fetches the signed constants file (`pkg/beckndefaults/beckn-constants.yaml`) from `main`, unless `pluginManager.becknConstants.disableRemoteRefresh` is `true`. A change to that file on `main` must stay valid for every supported line.

## How a backport is made

1. Merge the fix to `main`.
2. Make a branch from `release/X.Y` and copy the commits the pull request added to `main` with `git cherry-pick -x <commit>`: for a merge commit, the commits it merged, not the merge commit itself; for a squash merge, the squash commit. The `-x` adds a "cherry picked from commit …" line, so every commit on the line names its source.
3. Open a pull request into `release/X.Y`. Its description lists each source pull request, why it qualifies under the rules above, and what it changes for a caller or an operator.
4. No CI workflow tests pull requests, so run the tests yourself. Run `go vet ./...` and `go test ./...` in `golang:<go version in go.mod>-bookworm`, as a non-root user, on the line's last tag and on the pull request head, and compare the two. Put both results in the pull request.
5. Merge after review.

## How a release is made

What is checked is what ships: the release image is never rebuilt after it is checked.

1. **Release candidate.** Tag the release commit `vX.Y.Z-rc.N` (signed, annotated: `git tag -s`). From a clean checkout of that tag, build and push the candidate image. Build it with the final version, so the promoted image reports it:

   ```
   docker buildx build --platform linux/amd64,linux/arm64 -f Dockerfile.adapter-with-plugins \
     --build-arg ONIX_VERSION=vX.Y.Z --build-arg GIT_COMMIT=<short commit> \
     --build-arg GIT_TREE_STATE=clean --build-arg BUILD_DATE=<commit time, UTC, RFC 3339> \
     -t fidedocker/onix-adapter:X.Y.Z-rc.N --push .
   ```

   A release candidate carries no support promise.
2. **Check the candidate image** on both linux/amd64 and linux/arm64: signed requests through each receiver and caller module, catalog publish, update and retire, and each fixed bug with its reporter's steps. Record the candidate's index digest (`docker buildx imagetools inspect fidedocker/onix-adapter:X.Y.Z-rc.N`). A problem means a fix, a new commit and `rc.N+1`.
3. **Release.** Tag the same commit `vX.Y.Z` (signed, annotated). A patch for an older line is tagged on `release/X.Y`, never on `main`. Promote the checked image by its digest, not by its tag, so a later push to the rc tag cannot change what ships:

   ```
   docker buildx imagetools create -t fidedocker/onix-adapter:X.Y.Z fidedocker/onix-adapter@sha256:<checked digest>
   docker buildx imagetools inspect fidedocker/onix-adapter:X.Y.Z    # must show the checked digest
   ```

   Move `latest` the same way, and only when this is the highest version released.
4. **Publish the GitHub release** with these sections: "Changes since the previous release" (each with its pull request, and what it changes for a caller or an operator), "Configuration changes", "Upgrade notes" and, for a minor release, "Breaking changes". Give the image digest. Mark it as the latest release only when it is the highest version.
5. **Announce** it in [Discussions (Announcements)](https://github.com/beckn/beckn-onix/discussions/categories/announcements).
