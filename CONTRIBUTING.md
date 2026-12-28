# Contributing

Thanks for considering a contribution to `catalog-api`.

The [SweetRPG contribution policy](https://github.com/sweetrpg/.github/blob/master/CONTRIBUTING.md)
applies to this repo. Read it first: it covers signing, commit messages, AI-assisted work, review,
and credit. **All commits must be signed**, with a signature GitHub shows as Verified; we can't
merge a PR without that. This file covers what is specific to `catalog-api`.

## Branching

This repo follows the sweetrpg platform's git-flow convention:

* `develop` is the integration branch. All feature and fix branches merge here.
* `master` reflects the latest released state. Nothing is committed here directly.
* Branch names: `feature/<description>` for new functionality, `fix/<description>` for bug
  fixes, `hotfix/<description>` for urgent fixes to a released version.

```bash
git checkout develop
git pull
git checkout -b feature/my-change
# ... work, commit ...
git push -u origin feature/my-change
# open a PR: feature/my-change -> develop
```

## Running checks locally

```bash
go build -v ./...
go vet ./...
go test -v -coverprofile coverage.out ./...
```

The tests need a MongoDB: set `TEST_DB_URI`, for example
`TEST_DB_URI=mongodb://localhost:27017/unit-tests`.

Full local run (with Redis cache and MongoDB) is available via `scripts/run-docker-local.sh` /
`docker/docker-compose.yml`.

## Releases

Maintainers run the "Prepare Release" workflow, which opens a `release/<version>` PR into `master`
with an updated `CHANGELOG.md`. Merging that PR tags and publishes the release.
