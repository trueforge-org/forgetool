# Compose-backed container testing for containerforge

Status: implemented in forgetool (phases 1 to 3 of section 13) and prepared in a containerforge working branch. See
[section 15](#15-implementation-status) for what exists, what was verified and what is still open.

## 1. Context

containerforge builds 852 container images. Each app directory has a `settings.yaml` and a `container-test.yaml`.

CI runs this for each image:

```bash
forgetool containers test --image ghcr.io/trueforge-org/<app>@<digest> --config apps/<app>/container-test.yaml
```

That command (`cmd/containers_testcmd.go`, `pkg/containers/test/yaml_runner.go`) uses testcontainers-go to start **one container** from the image and run checks against it.

### Problems

| Problem | Evidence |
| --- | --- |
| Apps with dependencies are not tested at all | 97 apps have a non-empty `dependencies:` list (postgresql 45, mariadb 25, valkey 19, mongodb 4, ...). `app-builder.yaml` ("Check Whether Container Tests Can Run") skips them. Their `container-test.yaml` files say "narrowed: requires external postgresql". |
| `settings.yaml` is a roundabout way to describe a compose file | `pkg/containers/compose.go` (about 620 lines) turns it into compose YAML, including regex post-processing and `MY*PASS` / `MY*DB` placeholders. The website page still warns that dependencies "need to be manually connected". |
| Test-only runtime config lives in a file that is also used for health probing | `container-test.yaml` holds probes (`http`, `tcp`, `healthCommands`, `filePaths`) and test-only knobs (`runners`, `mainRunner`, `mounts`, `readOnlyRootfs`, `timeoutSeconds`). |
| The in-container probe is a bash YAML parser | `include/healthcheck.sh` parses the file with regexes. It is the `HEALTHCHECK` of the base image. |
| The two probe implementations disagree | With no `statusCode`, `healthcheck.sh` accepts any 2xx or 3xx. The Go test runtime expects 200. |
| "Runners" are a private mini-language | 205 apps use `runners:`, 52 use `mainRunner:` (43 of those only to set `enabled: false`). Only 1 app uses `mounts:` and 1 uses `readOnlyRootfs:`. |

### Goal

Reflect the TrueCharts model, but in docker-compose:

- A real `docker-compose.yaml` at the root of each app directory. It is the documented example for users and the base for tests.
- Files in `ci/` are overlays. Each one is a test scenario: `docker-compose.yaml + ci/A.yaml`, `docker-compose.yaml + ci/B.yaml`, and so on.
- `settings.yaml` goes away, because the compose file is the source of truth.
- Dependencies (database, cache) are ordinary services in that file, so they are started and wired during tests.
- The image under test always replaces the upstream or published image reference.

The current test stack (waits, exec checks, log dumping, timeouts) stays. It gets a compose backend.

## 2. The TrueCharts analogy

| TrueCharts | containerforge (proposed) |
| --- | --- |
| `values.yaml`: the default, user-facing example | `docker-compose.yaml` |
| `ci/*-values.yaml`: one test scenario each | `ci/*.yaml` |
| `ct install` runs chart + each ci values file | forgetool runs base + each `ci/*.yaml` as its own compose project |
| Helm merges values (maps merge, lists replace) | compose merge semantics (as `docker compose -f a -f b`) |
| Chart dependencies are installed with the chart | Dependencies are services in the same compose file |
| A chart with no `ci/` files is tested with defaults | Same: base alone is the single scenario |

Scenario rule (strict TrueCharts style):

- If `ci/` contains files, run **base + each file**. The bare base is not run separately.
- If `ci/` is empty or missing, run the **base alone**.

## 3. Per-app layout

```text
apps/immich/
  Dockerfile
  docker-bake.hcl
  start.sh
  docker-compose.yaml      # base: user-facing example and test base
  healthchecks.yaml        # renamed from container-test.yaml
  ci/
    main.yaml              # optional scenario overlays
    version.yaml
```

Removed after migration: `settings.yaml`, `container-test.yaml`.

Most Dockerfiles end with `COPY --chmod=0755 . /` (CI enforces it). Decided: `docker-compose.yaml` and `ci/` must never end up in an image. This is already guaranteed by `include/.dockerignore`, which CI copies into every build context: it is an allow-list (`/*`, then `!` entries), so anything not listed, including the compose file and `ci/`, is excluded. The one required change is the allow-list entry `!container-test.yaml`, which becomes `!healthchecks.yaml`, because the in-container probe reads that file on purpose. Lint should fail if `docker-compose.yaml` or `ci` ever appear in the allow-list.

## 4. docker-compose.yaml (the base)

The base is a normal compose file a user can run. Example for immich:

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/trueforge-org/forgetool/refs/heads/main/schemas/compose-forgetool.schema.json
x-forgetool:
  upstream-env-url: https://github.com/immich-app/immich
  test:
    timeoutSeconds: 300

services:
  immich:
    image: ghcr.io/trueforge-org/immich:rolling
    restart: unless-stopped
    cap_drop: [ALL]
    group_add: ["568"]
    ports:
      - "127.0.0.1:2283:2283"
    environment:
      TZ: Etc/UTC
      DB_HOSTNAME: postgresql
      DB_USERNAME: immich
      DB_PASSWORD: ${IMMICH_DB_PASSWORD:-changeme}
      DB_DATABASE_NAME: immich
      REDIS_HOSTNAME: valkey
    volumes:
      - /mnt/tank/apps/immich/config:/config
    depends_on:
      postgresql: {condition: service_healthy}
      valkey: {condition: service_healthy}

  postgresql:
    image: ghcr.io/trueforge-org/postgresql:rolling
    restart: unless-stopped
    environment:
      POSTGRES_DB: immich
      POSTGRES_USER: immich
      POSTGRES_PASSWORD: ${IMMICH_DB_PASSWORD:-changeme}
    volumes:
      - /mnt/tank/apps/immich/postgres:/config

  valkey:
    image: ghcr.io/trueforge-org/valkey:rolling
    restart: unless-stopped
    volumes:
      - /mnt/tank/apps/immich/valkey:/config
```

Rules:

- The app service is the service whose name equals the app directory name. `x-forgetool.service` overrides this.
- `healthcheck:` is not needed for services built from containerforge images: the image already declares `HEALTHCHECK`. `depends_on: service_healthy` therefore works out of the box. Third-party images must declare their own.
- Secrets use `${VAR:-default}`. The defaults are public examples, not real secrets. The old `MY*PASS` random generation is dropped. Tests get a per-run random value through interpolation (section 7).
- The old generator wrote a default for everything (`cap_drop`, `group_add`, `deploy.resources`, `shm_size`, `read_only: false` comments). Those become plain fields written once during migration, not generated defaults.

## 5. ci/*.yaml overlays

An overlay is a partial compose file. forgetool merges it over the base with compose-go's loader. `pkg/containers/compose.go` already does this through `mergeAndMarshal`, so the semantics are exactly those of `docker compose -f docker-compose.yaml -f ci/x.yaml`.

Examples:

```yaml
# ci/main.yaml: the default "does it start and answer" scenario (replaces mainRunner)
x-forgetool:
  test:
    mode: service
```

```yaml
# ci/version.yaml: a one-shot command (replaces a runner with expectedOutput)
services:
  immich:
    entrypoint: ["immich", "--version"]
x-forgetool:
  test:
    mode: oneshot
    expectedOutput: "v3."
    exitCode: 0
```

```yaml
# ci/readonly.yaml: replaces readOnlyRootfs
services:
  immich:
    read_only: true
    tmpfs: [/tmp]
```

```yaml
# ci/with-valkey-auth.yaml: exercises an optional dependency
services:
  valkey:
    command: ["valkey-server", "--requirepass", "${IMMICH_DB_PASSWORD:-changeme}"]
```

`x-forgetool` is **not** merged by compose-go (extension fields are opaque). forgetool deep-merges it separately: maps merge, lists replace, scalars override. This matches Helm values.

## 6. The `x-forgetool` block (test and tooling metadata)

Compose ignores `x-*` keys, so the file stays valid for plain `docker compose`.

| Key | Meaning | Replaces |
| --- | --- | --- |
| `service` | App service name. Defaults to the app directory name. | implicit |
| `skip` | String reason. When set, the scenario or app is skipped and the reason is reported. | `skip-container-tests`, `requires-kubernetes` |
| `upstream-env-url` | Link used by the website. | `upstream_env_url` |
| `test.mode` | `service` (default): start and wait. `oneshot`: run to completion. | `mainRunner` / `runners` |
| `test.timeoutSeconds` | Whole-scenario timeout. Runtime keeps the 180 second minimum. | `timeoutSeconds` |
| `test.expectedOutput` | Substring expected in output (`oneshot`). | `runners[].expectedOutput` |
| `test.exitCode` | Expected exit code (`oneshot`). | `runners[].exitCode` |

A JSON schema, `schemas/compose-forgetool.schema.json`, validates these keys. It replaces `schemas/container-settings.schema.json`. Everything outside `x-forgetool` is validated by the official compose spec schema (`docker compose config -q`).

## 7. Test-mode transform

After merging, forgetool rewrites the project before starting it. Real users never see these changes. They apply only to the test project.

1. **Image under test.** The app service image is replaced with `--image` (a digest reference). The same applies to any other service whose image is `ghcr.io/trueforge-org/<app>` or the same repository. Other containerforge dependencies (postgresql, valkey) stay on their published `rolling` tag.
2. **No fixed names.** `container_name` is removed. The project name is `cf-<app>-<scenario>-<random>`, so scenarios and apps never collide.
3. **Ephemeral ports.** Published ports are rewritten to a random host port on all interfaces (not pinned to loopback, because testcontainers reaches the daemon host through whatever address `Host()` returns, which can be a gateway or remote address). Ports probed by `healthchecks.yaml` are published automatically when the compose file does not publish them. Probes use the mapped port.
4. **Fresh storage.** Absolute host bind mounts (for example `/mnt/tank/...`) become per-run temp directories with `chown 568:568`. This reuses the logic of `MountConfig` / `applyContainerConfig` in `pkg/containers/test/testhelpers.go`.
5. **No restart loops.** `restart` becomes `"no"`, so a crash fails the scenario instead of looping.
6. **Interpolation.** `--env KEY=VALUE` (kept from today's CLI) and `VERSION` (from the environment) feed compose interpolation. The rest of the process environment is deliberately not used, so a scenario renders the same on every machine. Secrets use `${VAR:-changeme}`: both sides of a connection get the same default, so no per-run random values are needed.
7. **Cleanup.** The project is always torn down with volumes, even on failure.

`forgetool containers test --render` prints the transformed project so a failure can be reproduced locally with `docker compose -f - up`.

## 8. Scenario execution

Engine: the testcontainers-go compose module (`modules/compose`). It is a new dependency, accepted so the existing wait strategies keep working.

For each scenario, sequentially:

- **`service` mode**
  1. `Up` with a wait on the app service reaching Docker `healthy`. Dependencies are waited on through `depends_on`.
  2. Run the `healthchecks.yaml` probes with the existing helpers: `tcp` and `http` against the mapped ports, and `filePaths` and `healthCommands` via exec in the service container (`ServiceContainer`). Existing code in `testhelpers.go` (`CheckHealthAndWaits`, `CheckHealthCommands`) is reused through a small adapter that targets a compose-managed container.
- **`oneshot` mode**: run to exit, then assert `expectedOutput` and `exitCode` (today's `CheckRunnerOutput`).
- On failure, logs of all services are dumped (the current log-dump helper works per container, so it is called for every service).

The check that today's single `runners` standard run performs ("container starts and stays up") is covered by `service` mode.

## 9. healthchecks.yaml and a Go healthcheck binary

`container-test.yaml` is renamed to **`healthchecks.yaml`**. Its main job becomes the in-container health probe. The tests read the same file.

Contents are the probe sections only: `http`, `tcp`, `healthCommands`, `filePaths`. Test-only keys (`runners`, `mainRunner`, `mounts`, `readOnlyRootfs`, `timeoutSeconds`) move to the compose side (section 10).

### New shared package

`pkg/healthcheck` holds:

- config types, `Load`, `Validate` and the JSON schema for `healthchecks.yaml`
- the defaults, decided once (see below)
- probes: TCP dial, HTTP GET, `sh -c` exec, and `filePaths` existence
- the `HEALTHCHECK_PORT_<configured port>=<actual port>` override from `healthcheck.sh`
- the "main process is alive" fallback used when no probe is configured (including the tini child scan)

The forgetool test runner imports the same package for host-side waits, so the in-container probe and the CI test cannot drift.

### New binary

`cmd/forge-healthcheck` is a separate `main` package, built static (`CGO_ENABLED=0`):

- `forge-healthcheck [path]` runs the checks (default `/healthchecks.yaml`, then `/container-test.yaml` as a fallback during the transition).
- `forge-healthcheck --validate path` parses and counts checks without probing. It replaces `HEALTHCHECK_DRY_RUN=1` in `scripts/test-healthcheck-*.sh`.

Packaging:

- a second build in `.goreleaser.yaml` (linux amd64 and arm64), published as plain release binaries `forge-healthcheck_<version>_linux_<arch>` next to the existing archives, so a Dockerfile can fetch and checksum them with `ADD`. The existing archives, packages and AUR entry are restricted to the `forgetool` build.
- the base `ubuntu` image installs the binary, and its `HEALTHCHECK` changes to `CMD ["/usr/local/bin/forge-healthcheck"]`. This needs a forgetool release that contains the binary, so it is a follow-up after the first release.
- until then `include/healthcheck.sh` keeps working: it reads `/healthchecks.yaml` first and falls back to `/container-test.yaml`. It is deleted one release after the switch.

### Decision: default status code

Decided: with no `statusCode`, both the in-container probe and the tests accept any 2xx or 3xx. Before, `healthcheck.sh` did this and the Go test runtime required 200. A healthy login redirect should not fail a health probe. Apps that need exactly 200 set `statusCode: 200`.

## 10. Migration mapping

### settings.yaml to docker-compose.yaml

| settings.yaml | docker-compose.yaml |
| --- | --- |
| `ports[]` | `ports:` (`127.0.0.1:<p>:<p>`) |
| `env[]` (`name`, `default`) | `environment:` |
| `env[].required` | A comment, or `${VAR:?error}` where a value must be provided |
| `volumes[]` | `volumes:` (bind mounts under `/mnt/tank/apps/<app>/...`) |
| `cap_add`, `privileged`, `shm_size`, `resources` | Same-named compose fields (`cap_add`, `privileged`, `shm_size`, `deploy.resources`) |
| `compose:` (0 apps use it) | Merged straight into the service |
| `dependencies[]` | Extra services plus `depends_on: service_healthy` |
| `opt_dependencies[]` (77 apps) | Commented service block (as today), plus an optional `ci/with-<dep>.yaml` that enables it for tests |
| `MYPOSTGRESUSER`, `MYPOSTGRESDB` (etc.) | The app name, written literally |
| `MY*PASS` | `${<APP>_<DEP>_PASSWORD:-changeme}`. The same variable is used on both sides of the connection. |
| `upstream_env_url` | `x-forgetool.upstream-env-url` |
| `skip-container-tests`, `requires-kubernetes` | `x-forgetool.skip: "<reason>"` |

### container-test.yaml to healthchecks.yaml and ci/

| container-test.yaml | New location |
| --- | --- |
| `http`, `tcp`, `healthCommands`, `filePaths` | `healthchecks.yaml` (unchanged shape) |
| `timeoutSeconds` | `x-forgetool.test.timeoutSeconds` |
| `mainRunner` (env, entrypoint, cmd) | `services.<app>.environment`, `entrypoint`, `command` in `ci/main.yaml` |
| `mainRunner.enabled: false` | No `service`-mode scenario. If the app has only one-shot runners, every ci file is `mode: oneshot`. |
| `runners[i]` env, entrypoint, cmd | `ci/<name>.yaml` with native compose fields |
| `runners[i].expectedOutput`, `exitCode` | `x-forgetool.test.mode: oneshot`, `expectedOutput`, `exitCode` |
| `mounts[]` | `volumes:` in the base or an overlay |
| `readOnlyRootfs` | `read_only: true` in an overlay |

A real example, `affine` today:

```yaml
timeoutSeconds: 240
tcp: [{port: '3010'}]
runners: [{entrypoint: node --version}]
filePaths: [/app/dist/main.js, /app/scripts/self-host-predeploy.js, /app/static]
mainRunner: {enabled: false}
```

Becomes `healthchecks.yaml` (`tcp`, `filePaths`), `docker-compose.yaml` (affine + postgresql wired), and `ci/version.yaml` (`entrypoint: node --version`, `mode: oneshot`). With the database now present, the `tcp` check on 3010 can finally run, so `mainRunner.enabled: false` and its "narrowed" comment can go.

## 11. forgetool changes

| Area | Change |
| --- | --- |
| `cmd/containers_testcmd.go` | New flags: `--dir apps/<app>`, `--scenario <name>` (repeatable), `--render`. Keep `--image` and `--env`. Keep `--config` during the transition (legacy single-container path). |
| `pkg/containers/test/` | New compose runner: load base and overlays, deep-merge `x-forgetool`, run the transform, start the project, run waits. `yaml_runner.go` stays for legacy configs and is deleted last. |
| `pkg/healthcheck/` | New (section 9). `pkg/containers/test/testhelpers.go` probes call into it. |
| `cmd/forge-healthcheck/` | New binary. |
| `cmd/containers.go` | New `containers migrate-compose --app-dir ...`, reusing `BuildComposeYAML` and `ParseSettings` once, to write the first `docker-compose.yaml`, `healthchecks.yaml` and `ci/` files. |
| `pkg/website/container.go` (`writeComposePage`) | Embed `docker-compose.yaml` verbatim when present. Fall back to the generator until migration is done. |
| `pkg/containers/settings.go`, generator parts of `compose.go`, `schemas/container-settings.schema.json` | Removed in the final phase. Keep the merge helper (`mergeAndMarshal`). |
| `schemas/` | Add `compose-forgetool.schema.json`; move `container-test.schema.json` to a `healthchecks.schema.json` (healthcheck keys only) plus the `x-forgetool.test` schema. |
| `.goreleaser.yaml` | Second build for `forge-healthcheck`. |

## 12. containerforge changes

| File | Change |
| --- | --- |
| `.github/workflows/app-builder.yaml` | Remove the Python step that reads `settings.yaml` to decide whether to skip. forgetool reports `x-forgetool.skip` itself. |
| `.github/actions/app-tests` | Call `forgetool containers test --image ... --dir apps/<app>`. |
| `.github/workflows/container-test-lint.yaml`, `scripts/lint_container_tests.py` | Validate `healthchecks.yaml` and `x-forgetool` against schemas, and run `docker compose config -q` for every scenario. |
| `scripts/test-healthcheck-*.sh` | Use `forge-healthcheck --validate`. |
| Dockerfile `COPY` check in `app-builder.yaml` | Keep the check. Add the `.dockerignore` requirement. |
| `include/healthcheck.sh` | Shim, then removed. |
| `templates/docker-compose.md.tmpl` | Drop the "dependencies need to be manually connected" warning. |
| `.github/instructions/*`, `.github/agents/*` | Replace `settings.yaml` and `container-test.yaml` guidance. |

## 13. Rollout

1. **`pkg/healthcheck` and `forge-healthcheck`.** Same behaviour as today, plus the unified defaults. Ship in the base image behind the shim. No app changes.
2. **Compose test mode in forgetool**, next to the legacy `--config` path. Covered by unit tests with fixture compose files under `pkg/containers/testdata/`.
3. **`migrate-compose`** and website embedding.
4. **One containerforge PR** that migrates all apps mechanically. Apps with dependencies start with their services present but, where the wiring is unverified, with `x-forgetool.skip: "dependencies not wired yet"`, which keeps CI green and makes the gap visible.
5. **Wire dependency apps one at a time**, removing `skip` (97 apps, in batches by dependency type: postgresql, mariadb, valkey first).
6. **Delete legacy**: `settings.yaml`, `container-test.yaml` fallback, `--config`, `runners`, `mainRunner`, the generator code.

## 14. Risks and open questions

- **Dependency size.** The testcontainers compose module pulls in docker/compose v2. Approved, with no size check required.
- **CI cost.** A scenario with postgresql and valkey takes longer and uses more memory than one container. Per-app timeouts exist; consider whether the 852-app matrix needs concurrency limits.
- **Architectures.** Dependencies run on both amd64 and arm64 runners. Every containerforge dependency image must be multi-arch.
- **Dependencies in the same PR.** A PR that changes `postgresql` still tests dependants against the published `rolling` postgresql. A later `--image-override name=ref` flag could cover this.
- **Secrets in examples.** `${VAR:-changeme}` defaults are public. Docs should say to override them, and lint should reject defaults that look real.
- **Ignore list and `COPY . /`.** The ignore entries for `docker-compose.yaml` and `ci/` are required. The lint step in section 12 should fail if they are missing, and it should check that the built image does not contain them.
- **Probe parity.** The bash parser tolerates some odd YAML that a strict parser will reject. Run `forge-healthcheck --validate` over all 852 files in phase 1 to find the differences before any rollout.

## 15. Implementation status

forgetool (this repository):

| Item | State |
| --- | --- |
| `pkg/healthcheck` and `cmd/forge-healthcheck` | Done, with unit tests. On all 852 existing configs the Go parser reports the same check counts as `healthcheck.sh` (`--validate` against `HEALTHCHECK_DRY_RUN=1`). |
| Default status code | Done. No `statusCode` means any 2xx or 3xx in both the probe and the tests (`normalizeHTTPConfig`). |
| Compose test mode (`containers test --dir`, `--scenario`, `--render`) | Done. Verified end to end against a real Docker daemon with an app plus a `service_healthy` dependency: a service scenario and a oneshot scenario, image replacement, tcp, http, file and command waits, log dumps and teardown. |
| `containers migrate-compose` | Done. Run over all 853 containerforge apps (852 at analysis time, one app was added since): every generated `docker-compose.yaml` and all 464 base+overlay combinations pass `docker compose config -q`, every `healthchecks.yaml` parses strictly with the same probe count as the original, and all `x-forgetool` blocks validate against the schema. |
| Website embeds `docker-compose.yaml` | Done, with fallback to the settings generator. |
| Schemas | `schemas/healthchecks.schema.json` and `schemas/compose-forgetool.schema.json` added. |
| goreleaser | Second build and archive added; not run here (goreleaser is not installed in the dev environment). |
| Removal of `settings.go` and the generator | Not done on purpose: `migrate-compose` still needs them. Remove them after containerforge has migrated. |
| Legacy `--config` runner | Kept for the transition. |

containerforge (working branch, not pushed). Decision: keep both systems working for now, so the branch can merge before forgetool is released and the pin is bumped:

- every app carries both file sets: the legacy `settings.yaml` and `container-test.yaml`, and the new `docker-compose.yaml`, `healthchecks.yaml` and `ci/`. `migrate-compose` keeps the legacy files unless `--remove-legacy` is passed.
- the `app-tests` action picks the system per app: `--dir` when the installed forgetool supports it and the app has a `docker-compose.yaml`, otherwise the legacy `--config` run with the old skip rules (dependencies, `requires-kubernetes`, `skip-container-tests`). The workflow step that decides skips leaves compose apps to forgetool. Verified with an old forgetool built from `HEAD` and the new one.
- `include/.dockerignore` allow-lists both `container-test.yaml` and `healthchecks.yaml`; the `ubuntu` base image copies both; `healthcheck.sh` reads `healthchecks.yaml` first and falls back to `container-test.yaml`.
- the lint checks both sets, and fails when the probe sections of `container-test.yaml` and `healthchecks.yaml` drift apart.
- cleanup, later: once the pin supports `--dir` and the apps are verified, delete the legacy files (`git rm apps/*/settings.yaml apps/*/container-test.yaml`; do not use `migrate-compose --force` for this, it regenerates the compose files and would overwrite hand-wired ones), drop the legacy branch of the action and the drift rule.
- 101 apps carry `x-forgetool.skip`: 83 for dependencies not wired yet, 10 for `skip-container-tests`, 6 for `requires-kubernetes` and 2 for a disabled `mainRunner` with nothing else to run (the rest of the 97 apps with dependencies are in the first three groups; an explicit skip flag wins over the dependency reason). Wiring the 83 is the follow-up in phase 5

### Behaviour changes to be aware of

- A legacy runner that only set `entrypoint` or `cmd` started the container and checked nothing. It is migrated to a oneshot scenario, which also checks that the command exits 0. Runs that never exit will now time out; the migration warns about runners with no command at all.
- Apps whose legacy `mainRunner` was disabled and that had no runners were not tested at all. They migrate with `x-forgetool.skip: "mainRunner was disabled in container-test.yaml"`, so the gap stays visible.
- The base compose volumes (for example `/config`) are now mounted during the test as empty temporary directories owned by 568:568. The legacy runner mounted nothing unless `mounts:` was set.

### Local development caveats

- On Docker Desktop with a devcontainer, host bind mounts must exist on the host, so the temporary directories of the bind-mount rewrite cannot be created from inside the devcontainer. Run the full suite on a Linux host or in CI.
- If published ports are not reachable on the address testcontainers picks, set `TESTCONTAINERS_HOST_OVERRIDE` (for example `host.docker.internal`).
