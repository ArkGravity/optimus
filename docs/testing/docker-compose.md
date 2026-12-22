# Docker Compose GitOps — manual smoke checklist

> Run on a workstation with Colima's Docker runtime. Everything here is
> disposable: a throwaway PostgreSQL database, one container that acts as both
> the SSH Docker host and the SSH Git server, and a freshly generated SSH key.
> Never reuse the key, never print it, and never point this at a shared DB.

The smoke is API-driven (`curl` + `jq` against `/api/v1/*`, fixed envelope).
The same steps can be walked through the UI: repositories under Credentials >
Git Repositories, applications under Docker > Compose (the application form
links to the repository page).

## 0. Runtime

- [ ] `colima status` shows the docker runtime; note the socket it reports.
- [ ] `docker info` and `docker compose version` succeed on the `colima` context.
- [ ] Keep work files (SSH key, logs, tokens) under the ignored `tmp/` tree.

## 1. Disposable database and server

- [ ] Do not touch an existing dev database. Start a separate
  `postgres:17-alpine` container on a loopback port (for example
  `127.0.0.1:55432`) with its own database name.
- [ ] Export `OPTIMUS_DATABASE_DSN` for that DB, a 32+ byte
  `OPTIMUS_JWT_SECRET`, the Dev `OPTIMUS_VAULT_MASTER_KEY` from
  `.env.example`, `OPTIMUS_SERVER_PORT` (for example 18080) and a long
  `OPTIMUS_ASSETS_SYNC_STARTUP_DELAY`.
- [ ] `go build -o tmp/<dir>/optimus ./cmd/optimus`, then `optimus migrate`
  (expects version 22) and `optimus seed`. Redirect seed output to a file;
  read the one-time admin password from it with `jq` without echoing it.
- [ ] Start `optimus server`; `GET /api/v1/health` returns `{"db":"ok",...}`.
- [ ] `POST /auth/login` returns an access token; `GET /me` works.

## 2. SSH Docker host and Git server

- [ ] `ssh-keygen -t ed25519 -N ''` into `tmp/` (mode 0600).
- [ ] `docker run -d --name optimus-smoke-host -p 127.0.0.1:2222:22
  -v /var/run/docker.sock:/var/run/docker.sock
  -v /opt/optimus/compose:/opt/optimus/compose --entrypoint sleep
  docker:27-cli infinity`. Both paths resolve inside the Colima VM, so
  relative bind mounts such as `./data` land in the same directory the host
  user sees. This fixture therefore uses `/opt/optimus/compose` as the host's
  compose directory instead of the default under the user's home, which
  exists only inside the container.
- [ ] Inside: `apk add --upgrade openssh openssh-client-common git` (the image
  ships an older client that conflicts without `--upgrade`), `ssh-keygen -A`.
- [ ] Create a group with the socket's GID (`stat -c %g` in the VM) and a
  `deploy` user in it; create a `git` user with `/usr/bin/git-shell`. Unlock
  both (`!` -> `*` in `/etc/shadow`) and authorize the public key.
- [ ] `chown deploy /opt/optimus/compose`; `git init --bare -b main
  /srv/git/apps.git` owned by `git`.
- [ ] Set `AllowTcpForwarding yes` in `sshd_config` (Alpine ships `no`;
  Optimus reaches the Engine through SSH Unix-socket forwarding, which this
  sshd also refuses with `no`), then start `/usr/sbin/sshd`.
- [ ] Commit `apps/web/compose.yaml` from a working clone inside the container:
  `nginx:1.27-alpine`, a named volume (`cache:/var/cache/nginx`), a
  `./data:/data` bind mount and an interpolated variable
  (`SMOKE_GREETING: ${SMOKE_GREETING:?...}`).

## 3. Register resources

- [ ] `POST /credentials/ssh-keys` (username `deploy`, private key) -> id.
- [ ] `POST /docker/hosts/probe` without `compose_root` -> `ok: true`,
  `host_key_fingerprint`, and `compose.ok: true` with
  `compose.root: /home/deploy/optimus-compose` (detected from `$HOME`).
- [ ] Probe with `compose_root: /opt/forbidden` -> `ok: true`,
  `compose.ok: false`, `compose.message_key:
  docker.host.compose.root_not_writable`.
- [ ] `POST /docker/hosts` with that fingerprint and
  `compose_root: /opt/optimus/compose`; `POST /docker/hosts/:id/test` ->
  `ok: true`, `compose.ok: true`, `compose.root: /opt/optimus/compose`.
- [ ] `POST /credentials/git-repos/probe` and `POST /credentials/git-repos` with URL
  `ssh://git@127.0.0.1:2222/srv/git/apps.git`, `auth_type: ssh_key`, the same
  key -> fingerprint pinned, `last_check_ok: true`.
- [ ] `GET /credentials/git-repos/:id/branches` -> `main`;
  `GET /docker/compose-apps/repo-dirs?repo_id=:id&branch=main` -> `apps/web`.
- [ ] `DELETE /credentials/ssh-keys/:id` while the repository uses it ->
  `45002`.
- [ ] `POST /docker/compose-apps` (`path: apps/web`, project `smoke-web`) ->
  `runtime_state: not_deployed`.
- [ ] `PUT /docker/compose-apps/:id/env {"set":{"SMOKE_GREETING":"<value>"}}`
  -> returns keys and revision only, never the value.

## 4. Lifecycle

- [ ] Deploy `{"action":"up"}`; poll the deployment until `succeeded`.
  Status `synced`; services show the expected image; `runtime_state:
  deployed`.
- [ ] Host: `/opt/optimus/compose/smoke-web/.env` is mode `600`; container sees
  the variable; deployment output, server log, audit rows and a `pg_dump` do
  not contain the value.
- [ ] Write a file into `./data` (for example from the container's `/data`).
- [ ] Commit an image-tag change (`nginx:1.27.3-alpine`) and push. Status
  `out_of_sync` with reason `new_commit` (and `env_changed` after a PUT env).
- [ ] Deploy again -> `synced`, new image running, the `./data` file survives.
- [ ] `{"action":"down"}` -> `runtime_state: stopped`, status `stopped`, no
  project containers, named volume still exists.
- [ ] `{"action":"down","remove_volumes":true}` without or with a wrong
  `confirm_project` -> `40002 docker.compose.confirm_project_required`.
- [ ] `{"action":"down","remove_volumes":true,"confirm_project":"smoke-web"}`
  -> volume gone; `.env`, `compose.yaml` and `data/keep.txt` still present.
- [ ] Deploy `up` again, then `DELETE
  /docker/compose-apps/:id?mode=teardown&remove_volumes=true&confirm_project=smoke-web`
  -> `leftover_note: true`; containers, network and volume gone; only `data/`
  (with the file) remains in the project directory; GET returns 40401.
- [ ] Audit log has `docker.compose_app.create|env|delete`,
  `docker.compose.deploy.up|down` and `docker.compose.down_volumes`; env audits
  list key names only.
- [ ] Audit log has `credentials.git_repo.create` and `credentials.consume`
  rows for the repository with purposes such as `docker.compose.deploy`; no
  row contains a token or key.

## 5. Cleanup

- [ ] With the application still live, `DELETE /credentials/git-repos/:id` ->
  `45001`. After the application is deleted, delete the repository, host and
  SSH key through the API.
- [ ] Stop the server; `docker rm -f -v optimus-smoke-host <db-container>`;
  remove the smoke network.
- [ ] Remove VM paths through a throwaway container, for example
  `docker run --rm -v /opt:/x alpine rm -rf /x/optimus` when `/opt/optimus`
  did not exist before the smoke.
- [ ] Optionally remove pulled images; delete the `tmp/` work directory
  (it holds the private key). Never stop or delete Colima or its cluster.
