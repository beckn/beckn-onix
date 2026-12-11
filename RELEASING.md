# Releasing Beckn-ONIX

This document says what each kind of release may contain, which release lines are supported, and how a fix reaches an older line. [SECURITY.md](SECURITY.md) has the support dates.

## What a version number promises

Versions follow `MAJOR.MINOR.PATCH`.

- **A patch release** (1.9.5 to 1.9.6) contains fixes only. It adds no feature and no configuration key, removes or renames no field, code or setting, and gives the same result for every valid request. It is meant to be a drop-in upgrade: change the image tag and restart.
- **A minor release** (1.9 to 1.10) can add features. It is the only kind of release that may change behaviour you depend on. Every such change is listed under "Breaking changes" in its release notes, and is posted in [Discussions (Announcements)](https://github.com/beckn/beckn-onix/discussions/categories/announcements) before the release.

## Branches

- `main` holds the next minor release. Every change lands here first.
- `release/X.Y` holds a supported older line, for example `release/1.9`. Patch releases for that line (v1.9.6, v1.9.7 and so on) are tagged on it. It only ever receives fixes copied from `main`.

## What is copied to an older line

A fix is copied (backported) to a supported older line when it is one of these:

1. a security fix;
2. a fix for lost or corrupted data, or for wrong signed output;
3. a fix for a regression introduced by an earlier patch release of that line;
4. a fix for a crash, or for a valid request being refused, that has no workaround.

It must also:

- be merged to `main` first, so the fix cannot go missing from the next minor release;
- be small, and bring its test with it;
- add no configuration key and no dependency upgrade, unless the upgrade is itself the fix.

Features, refactors and renamed or removed fields, codes or settings are never copied to an older line.

## How a backport is made

1. Merge the fix to `main`.
2. Make a branch from `release/X.Y` and copy each commit with `git cherry-pick -x <commit on main>`. The `-x` adds a "cherry picked from commit …" line, so every commit on the line names its source on `main`.
3. Open a pull request into `release/X.Y`. Its description lists each source pull request and why it qualifies under the rules above.
4. No CI workflow tests pull requests, so run the tests yourself. Run `go vet ./...` and `go test ./...` in `golang:<go version in go.mod>-bookworm`, as a non-root user, on the line's last tag and on the pull request head, and compare the two. Put both results in the pull request.
5. Merge after review.

## How a release is made

1. Tag the release commit with a signed, annotated tag: `git tag -s vX.Y.Z -m "vX.Y.Z"`. A patch for an older line is tagged on `release/X.Y`, never on `main`.
2. Build and push the image from a clean checkout of the tag:

   ```
   docker buildx build --platform linux/amd64,linux/arm64 -f Dockerfile.adapter-with-plugins \
     --build-arg ONIX_VERSION=vX.Y.Z --build-arg GIT_COMMIT=<short commit> \
     --build-arg GIT_TREE_STATE=clean --build-arg BUILD_DATE=<UTC time, RFC 3339> \
     -t fidedocker/onix-adapter:X.Y.Z --push .
   ```

   Move the `latest` image tag only when this is the highest version released.
3. Publish the GitHub release with these sections: "Changes since the previous release" (each with its pull request), "Breaking changes" (for a patch release: none) and "Configuration changes" (for a patch release: none). Mark it as the latest release only when it is the highest version.
4. Post the release in [Discussions (Announcements)](https://github.com/beckn/beckn-onix/discussions/categories/announcements).
