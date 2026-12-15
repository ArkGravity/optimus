# Docker hosts over SSH

Optimus manages remote Docker Engines by opening an SSH session to the host and
speaking the Docker API on the configured Unix socket (default
`/var/run/docker.sock`). Image and container lists are live reads; only host
connection metadata is stored.

## Connect a host

1. Prefer an existing SSH Key credential, or choose password auth and enter a
   username/password. Passwords are vault-encrypted on the host row and never
   returned by the API.
2. Enter the SSH address and port, and confirm the socket path if it is not the
   default.
3. Use **Test connection** before Save. Save itself probes first and only
   persists the host after a successful probe; the saved host's Reachable/
   Unreachable status is then recorded. The SSH host key fingerprint is pinned
   on first use; see [Host key pinning](#host-key-pinning-and-re-trust).
4. On Images and Containers, select the host with HostPicker. The picker never
   auto-selects.

Required Optimus permissions: `docker:environment:read` for lists and tests;
`docker:environment:write` for host mutations, image delete/prune and container
start/stop/restart/delete. Selecting an SSH Key also needs
`credentials:ssh_key:read`. Live SSH key references refuse credential deletion.

Available since v0.1.4 (migration 00021). After upgrading, custom roles need
explicit `docker:environment:*` grants; see [upgrade](recovery.md#upgrade-a-release).

## Compose applications (GitOps)

A compose application binds a Git repository directory to one Docker host and
project name. Optimus clones the repository in memory, delivers the manifest
files to the host over SSH and runs `docker compose` there. Applications and
repositories live under Docker > Compose.

### Host prerequisites

- Docker Compose v2 plugin: `docker compose version` must work for the SSH
  user. The legacy `docker-compose` binary is not used.
- The SSH user needs access to the Docker socket (typically membership of the
  `docker` group) and write access to the host's compose directory (below).
- sshd must allow forwarding to the Docker socket: `AllowTcpForwarding yes`
  (or `local`) in `sshd_config`, then reload sshd. Alpine and some hardened
  images default to `no`, which makes the host test fail with "Docker socket
  unavailable on host".

### Compose directory

Each host has one compose directory; every project is delivered to
`<compose directory>/<project>`, with a per-deployment staging copy under
`<compose directory>/.staging`.

- By default it is `<SSH user home>/optimus-compose`, so no `sudo` or
  host-side preparation is needed. **Test connection** (in the host form or the
  host list) reads the SSH user's real `$HOME`, creates the directory, checks
  that it is writable and that `docker compose` runs, and reports the result.
  The form fills in the detected directory; a host saved without one gets it on
  its first successful test (audited as `compose_root_set`).
- Any other absolute path the SSH user can write may be entered instead, for
  example `/srv/optimus-compose` after
  `sudo install -d -o <user> /srv/optimus-compose`. Only letters, digits, `.`,
  `_`, `-` and `/` are accepted.
- Deploying to a host without a compose directory is refused with "run Test
  connection on the Docker host first".
- The directory is locked once any live application on the host has been
  delivered or has a pending or running deployment; delete those applications
  (which removes their files) before changing it.
- Relative bind mounts such as `./data` live inside the compose directory, so
  place it on a filesystem with enough space for application data. Data under
  a home directory is removed if the user's home is deleted. On SELinux hosts,
  bind mounts need the usual `:z`/`:Z` labels wherever the directory lives.

### Permissions

Every compose route needs `docker:environment:read` plus a compose permission:
`docker:compose:read` (lists, status, files, deployment history),
`docker:compose:write` (repositories, applications, environment, connection
test) and `docker:compose:deploy` (up/pull/down). Deleting an application needs
both write and deploy. Custom roles need explicit grants after upgrading.

### Repository URLs and credentials

Repository URLs must be `https://` or `ssh://` (or scp-style) and must not
embed credentials; use the SSH key or token fields instead. Tokens are stored
encrypted in the vault and never returned.

### `.env` semantics

- The application's environment is edited from the UI and stored encrypted;
  only key names are shown afterwards and audited.
- Optimus writes a `.env` file next to the manifest. It is the merge of the
  repository directory's own `.env` (if any) and the keys saved in Optimus;
  vault keys win on conflict. The file is written with mode 0600 and is never
  part of the delivered manifest list.
- Compose uses `.env` only for variable interpolation (`${VAR}`). To inject
  values into a container, reference them in the compose file, for example
  `env_file: .env`.
- Changing the environment marks the application as drifted until it is
  deployed again.

### Data, volumes and deletion

- Bind-mount data placed under the project directory survives redeploys and
  application deletion. Delete removes only the delivered manifest files and
  `.env`; the managed directory is never deleted recursively.
- Deleting with Teardown runs `docker compose down`. Selecting "remove
  volumes" (it requires typing the project name) adds `-v`, which removes named
  non-external volumes and anonymous volumes of the project. External volumes
  and bind mounts are kept.
- Detach removes the application from Optimus and leaves the project running.
- Service image references are stored with each deployment for drift
  detection. Do not put secrets in image names or tags.
- A deployment that times out (10 minutes) may leave
  `<root>/.staging/<project>-<id>` on the host containing a merged `.env`.
  Remove it manually.

### Upgrading a database that ran the earlier 00022

Migration 00022 gained `docker_hosts.compose_root` after the `main-558ce0b`
and `main-9b54873` images were published, before any release. A database that
already applied the earlier 00022 records version 22 and would not receive the
column. Before starting a newer image on such a database:

1. Stop Optimus.
2. With the **previously deployed** image or binary, roll back exactly one
   migration: `optimus migrate -dir down` (it should report version 21). This
   drops the compose tables, their data (repositories, applications, encrypted
   environments, deployment history) and the pinned Docker host keys.
3. Start the new image; its `migrate` step re-applies 00022. Re-create the
   repositories and applications; host keys are pinned again on the next
   connection.

Files already delivered to hosts are not touched; remove a project manually
with `docker compose -p <project> down` in its old directory if needed.

### Host key pinning and re-trust

Docker hosts and Git SSH repositories use trust on first use: with no pinned
fingerprint, the first successful connection pins whatever SSH host key the
server presents. Saving a host probes it and its first connection pins the key;
saving an SSH repository pins the key its own probe observed. The UI does not
ask you to confirm the fingerprint, so compare the value shown in the Hosts or
Git repositories list with the server's key out of band (for example
`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on the server).

A later mismatch fails the connection (code 44106) and never reconnects
silently. After a legitimate key change, an operator with write access uses
**Re-trust** on the host (`/docker/hosts/:id/retrust`, requires
`docker:environment:write`) or on the repository
(`/docker/git-repos/:id/retrust`, requires `docker:compose:write`). Re-trust
only clears the pin; the next successful connection (test, branch list,
status, file view or deploy) pins the key presented then. Verify the new
fingerprint in the list out of band right after re-trusting.
