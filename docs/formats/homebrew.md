<!--
SPDX-FileCopyrightText: The OpenArtifact Authors

SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Homebrew

Use a Homebrew repository to install Homebrew packages on macOS and Linux through your own server. There are two types:

- A **proxy** repository caches Homebrew's own packages. `brew` reads the package index and downloads the prebuilt packages (bottles) from OpenArtifact, which fetches each one once. Curation rules decide which bottles may be served.
- A **hosted** repository stores [bottles you build yourself](#host-your-own-bottles). The formulae stay in your own tap, a Git repository that OpenArtifact does not host.

| Item | Value |
|---|---|
| Client setup (proxy) | `HOMEBREW_API_DOMAIN=https://HOST/repos/REPO/api` and `HOMEBREW_ARTIFACT_DOMAIN=https://HOST/repos/REPO` |
| Client setup (hosted) | `root_url "https://HOST/repos/REPO/bottles"` in the formula |
| Publish (hosted) | `PUT /bottles/NAME-VERSION.TAG.bottle.tar.gz` |
| Format id | `homebrew` |
| Repository types | [hosted](#host-your-own-bottles), [proxy](#create-a-proxy-repository) |
| Default upstream (proxy) | `https://formulae.brew.sh` for the index, `https://ghcr.io` for the bottles |

There are no group repositories of this format: creating one is refused. Homebrew signs its package index, so a server cannot add packages to it or merge two of them. That is also why a hosted repository has no index and needs a tap.

Files cached by a proxy are shown in the repository's cache listing and are evicted with the usual [proxy cache controls](../repositories/hosted-proxy-group.md#cache-ttls). Cleanup policies and promotion apply to hosted repositories only. Federation does not cover this format.

## Create a proxy repository

Create the proxy as an administrator. The default upstream is Homebrew itself, so no other field is needed. Make the repository public if you can: `brew` sends no credentials when it reads the package index (see [private repositories](#private-repositories)).

Web UI: choose **New repository**, type **Proxy**, format **Homebrew**.

API:

```sh
curl -X POST HOST/api/v1/repositories -H "Authorization: Bearer <TOKEN>" \
  -H 'Content-Type: application/json' \
  -d '{"name":"brew","format":"homebrew","repo_type":"proxy","public":true}'
```

Declarative config, applied with `oa apply -f brew.yaml` ([declarative config](../integrations/declarative.md)):

```yaml
apiVersion: openartifact.io/v1
kind: Repository
metadata:
  name: brew
spec:
  format: homebrew
  repo_type: proxy
  public: true
```

The repository fields are described in [creating repositories](../repositories/hosted-proxy-group.md#creating-repositories).

To use another mirror, set `upstream_url` to a URL that serves both `/api/...` and `/v2/homebrew/...` below it, such as a Homebrew repository on another OpenArtifact server. `upstream_username` and `upstream_password` are sent to such a mirror only. The public sources are always read without credentials.

## Client setup for a proxy

Set these variables in the shell profile (`~/.zprofile` or `~/.bash_profile`) of every machine. The web UI connect panel shows them with your own URL.

```sh
export HOMEBREW_API_DOMAIN=https://HOST/repos/REPO/api
export HOMEBREW_ARTIFACT_DOMAIN=https://HOST/repos/REPO
export HOMEBREW_ARTIFACT_DOMAIN_NO_FALLBACK=1
```

Then run `brew update` and `brew install NAME` as usual.

Without `HOMEBREW_ARTIFACT_DOMAIN_NO_FALLBACK`, `brew` downloads a bottle from `ghcr.io` when OpenArtifact does not serve it. That includes a bottle a curation rule blocks, so set the variable where the rules must hold.

Do not use `HOMEBREW_BOTTLE_DOMAIN`. It asks for bottles by a file name this repository does not serve, and sends no token for them.

### Private repositories

This section is about a proxy; for a hosted repository see [install](#install).

Create an API token as described in [authentication](../security/authentication.md); read access is enough. Give it to `brew` for the bottles:

```sh
export HOMEBREW_DOCKER_REGISTRY_TOKEN=<TOKEN>
```

`brew` has no setting for a login to the package index. With a private repository it gets a `401`, prints a warning and reads the index from `formulae.brew.sh`. Bottles still come from OpenArtifact.

## What is cached

All paths are relative to `HOST/repos/REPO`.

| Request | Behaviour |
|---|---|
| `api/....json` | The package index and the other documents of `formulae.brew.sh`. Cached for the repository's cache TTL and served unchanged. |
| `v2/homebrew/TAP/NAME/manifests/sha256:...` | The description of a bottle. Checked against its digest and cached for good. |
| `v2/homebrew/TAP/NAME/manifests/VERSION` | The same by version. Cached for the cache TTL. |
| `v2/homebrew/TAP/NAME/blobs/sha256:...` | A bottle. Checked against its digest and cached for good. |

Any other path answers `404`, including images on `ghcr.io` that do not belong to Homebrew. Every document is checked before it is cached, so a login page from a captive portal is not stored. `brew` checks the signature of the index and the checksum of every bottle itself.

## Host your own bottles

You need a hosted repository for the bottles and a tap for the formulae. A tap is a Git repository named `homebrew-TAP` with the formulae in `Formula/`; keep it on any Git server your users can reach.

Create the repository as an administrator:

```sh
curl -X POST HOST/api/v1/repositories -H "Authorization: Bearer <TOKEN>" \
  -H 'Content-Type: application/json' \
  -d '{"name":"brew-own","format":"homebrew","repo_type":"hosted","public":false}'
```

### Publish

Run these steps on each system you build for. The example is a formula `hello` in the tap `acme/tools`.

1. Build the package and pack it as a bottle:

   ```sh
   brew install --build-bottle acme/tools/hello
   brew bottle --json --root-url=https://HOST/repos/REPO/bottles acme/tools/hello
   ```

   `brew` prints the names of the two files it writes. It adds a rebuild number (`.bottle.1.tar.gz`) when the tap already has this version; use the name as printed.

2. Upload the bottle. The `/` at the end makes `curl` keep the file name:

   ```sh
   curl -f -u USER:TOKEN -T hello--1.0.0.arm64_tahoe.bottle.tar.gz https://HOST/repos/REPO/bottles/
   ```

3. Add the bottle to the formula, then commit and push the tap:

   ```sh
   brew bottle --merge --write hello--1.0.0.arm64_tahoe.bottle.json
   ```

   The formula now has a `bottle` block with your `root_url` and the checksum.

You can also upload a bottle on the repository page of the web UI.

The server reads the formula and version from the bottle and refuses a file whose name says something else. `brew bottle` writes `hello--1.0.0...` to disk but downloads `hello-1.0.0...`; the server accepts both names for the same file. A stored bottle cannot be replaced: build again with another rebuild number, which gives the file another name.

### Install

```sh
brew tap acme/tools https://git.example.com/acme/homebrew-tools.git
brew trust acme/tools
brew install acme/tools/hello
```

`brew` asks for `brew trust` once for every tap that is not Homebrew's own.

If the repository is private, each machine also needs a token with read access. `brew` has no setting for it, but its downloads can use `~/.netrc`:

```sh
echo "machine HOST login USER password TOKEN" >> ~/.netrc
chmod 600 ~/.netrc
echo netrc > ~/.brew-curlrc
export HOMEBREW_CURLRC=~/.brew-curlrc
```

Here `HOST` is the host name alone, without `https://` or a port. Put the last line in the shell profile.

### Delete

```sh
curl -f -X DELETE -u USER:TOKEN https://HOST/repos/REPO/bottles/hello-1.0.0.arm64_tahoe.bottle.tar.gz
```

The bottle moves to the [trash](../operations/trash.md). Remove it from the formula too, or `brew install` fails to download it.

## Minimum age and curation

These apply to proxy repositories.

Rules follow [Package curation](../repositories/hosted-proxy-group.md#package-curation). The format-specific parts:

- **Names.** A rule names a formula as `brew` does: `jq`, `openssl@3`, `gtk+3`.
- **Versions.** The version is the one `brew list --versions` shows, with its revision: `3.24.52_1`. Use `*` to match any.
- **A blocked version** stays in the index, because the index is signed. Its bottle answers `403`. The server reads the version from the bottle, so it downloads a bottle before it can refuse it.
- **A file that states no version** is refused while curation is on.
- **Minimum age.** `min_age_hours` holds nothing back for this format. Use curation rules to block versions.

## Limits and behaviour

- **No Git hosting.** OpenArtifact stores the bottles of a tap, not the tap.
- **Bottles only.** Casks, source archives and formula files are downloaded from their own sites, not through OpenArtifact. A formula without a bottle for your system is built from source and needs Internet access.
- **Homebrew itself** is updated with Git from GitHub. Set `HOMEBREW_BREW_GIT_REMOTE` to use a Git mirror.
- **Third-party taps.** With `HOMEBREW_ARTIFACT_DOMAIN_NO_FALLBACK` set for a proxy, bottles that another tap keeps on `ghcr.io` cannot be installed.
- **No vulnerability scans.** The advisory sources have no Homebrew packages.
- **License policies** do not block an upload. The license is shown when the formula states it as one string.
- **Size.** A hosted bottle can be up to 4 GiB.
- **Read-only proxy.** In a proxy repository, everything that is not a `GET` or `HEAD` answers `405`.
- **Quota and cache.** Proxy caches are not metered by [storage quotas](../repositories/cleanup-and-quotas.md#what-counts).

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `401` on `packages....jws.json`, then the install goes on | The repository is private. | Make it public, or accept that the index comes from Homebrew. |
| `401` on a manifest or blob | The token is missing or wrong. | Set `HOMEBREW_DOCKER_REGISTRY_TOKEN`. |
| `403` on a blob | Curation holds the version back. | Choose another package or change the rules. |
| `404` on every path | The upstream URL ends in `/api`, or `HOMEBREW_API_DOMAIN` does not. | Use `https://formulae.brew.sh` as the upstream and `.../repos/REPO/api` in the client. |
| `502` on a file | The upstream is unreachable, or sent something that is not the file asked for. Nothing is cached. | Check that the server reaches `formulae.brew.sh` and `ghcr.io` (which sends bottles on to `pkg-containers.githubusercontent.com`). |
| `400` on upload, "does not match the file name" | The file was renamed, or belongs to another version. | Upload the file under the name `brew bottle` gave it. |
| `404` on upload | The path is not `bottles/` or the file is not a `.bottle.tar.gz`. | Check the URL, and that it ends in `/`. |
| `409` on upload | This bottle is stored already. | Build it again with another rebuild number, or delete the stored one first. |
| `401` when `brew` downloads a hosted bottle | The repository is private and `brew` sent no token. | Set up `~/.netrc` and `HOMEBREW_CURLRC`, see [install](#install). |
| Creating a group repository is refused | The format has no groups. | Create a hosted or proxy repository. |
