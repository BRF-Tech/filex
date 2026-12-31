# Installation

Pick the path that matches how far you want to go. Trying it out?
[**Minimal**](#minimal) is one command, and you are signed in five minutes later.

| Path | What you get | Best for |
|---|---|---|
| [**Minimal**](#minimal) | One container, SQLite, a local folder. No external services. | Trying it out, small/personal use |
| [**Full stack (Compose)**](#full-stack-docker-compose) | filex + PostgreSQL + Redis + an S3 server + Caddy (auto-HTTPS); an ONLYOFFICE Document Server optional. | Real self-hosting, teams |
| [**Kubernetes (Helm)**](#kubernetes-helm) | Helm chart with toggles for the same components. | Clusters |
| [**App stores**](#app-stores) | Ready-made packages for CasaOS, Runtipi, Unraid, Portainer, TrueNAS. | Home servers / NAS |
| [**Binary**](#binary) | A single static binary. | No Docker, systemd, edge devices |

A graphics card for the video apps' conversions, on any of these paths:
[GPU installation (for videos)](#gpu-installation-for-videos).

All paths end at the same place: the app at `…/admin` (the operator's door) or at
`…/drive` (the neutral door, for the accounts you hand out). Both open **Home** -
your storages, what you opened last, what you starred - with the admin panel one
click away from the explorer's header for whoever is allowed it, and both start
with a first-run admin account (see [First run](#first-run)).

**Images.** `ghcr.io/brf-tech/filex:latest` is the full-featured image
(thumbnails for image/video/pdf/office included). `…:slim` is a smaller image
without the thumbnail toolchain - thumbnails then degrade to placeholder cards.
The binary inside both is identical; only the runtime tooling differs.

---

## Minimal

The fastest way to a running instance - SQLite, embedded search + thumbnails,
one local storage folder, nothing external.

```bash
docker run -d --name filex -p 5212:5212 \
  -e FILEX_PUBLIC_URL=http://localhost:5212 \
  -e FILEX_DEFAULT_STORAGE_DRIVER=local \
  -e FILEX_DEFAULT_STORAGE_PATH=/srv/files \
  -v filex-data:/data \
  -v "$PWD:/srv/files" \
  ghcr.io/brf-tech/filex:latest
```

The two `FILEX_DEFAULT_STORAGE_*` variables are what make the explorer show
something. Without them filex boots with no storage at all and the UI says
*"No storage configured"* - correct, and a poor first minute. With them, the
folder you bind at `/srv/files` is seeded as a **local** storage named `Files`
on first boot, so your files are there when you log in.

> `/data` and `/srv/files` are different things and should not be the same
> directory: `/data` is filex's own state (SQLite database, search index,
> thumbnail cache, first-run secret), `/srv/files` is content. A named volume
> for the first and a bind mount for the second keeps them apart.

Open <http://localhost:5212/admin> and grab the first-run password from the logs
(`docker logs filex`).

Prefer Compose? Use [`deploy/compose/docker-compose.minimal.yml`](../deploy/compose/docker-compose.minimal.yml):

```bash
cd deploy/compose
docker compose -f docker-compose.minimal.yml up -d
docker compose -f docker-compose.minimal.yml logs -f      # first-run creds
```

It mounts `./files` into the container at `/srv/files` and seeds it as the
default **local** storage, so anything you drop into `deploy/compose/files`
shows up in the explorer with no setup at all. More drivers - S3, SFTP,
WebDAV, FTP, SMB - are added from the admin UI (see [STORAGE.md](STORAGE.md)).

> Set `FILEX_PUBLIC_URL` to the URL people actually open. Behind a reverse proxy
> that's your `https://…` domain - it's baked into share links, the links in
> emails, the OIDC redirect, and the callbacks of an ONLYOFFICE Document
> Server, if you connect one. Left out, set it after the first sign-in under
> *Admin → General → Public address*
> ([Public URL](CONFIGURATION.md#public-url)).

**Office documents.** To edit Word, Excel and PowerPoint files, install the
**Office editor app** once you are signed in (*Admin → Apps and plugins → Apps*, or
from the [filex Apps](https://apps.filex.sh) store): it edits them in the
browser, alone or together, and needs no other container; from its 0.4.0 it
also brings the office engine filex runs on the server for office thumbnails
and the apps' office conversions. filex does not install it by itself. See
[ONLYOFFICE.md → The Office editor app](ONLYOFFICE.md#the-office-editor-app).

---

## Full stack (Docker Compose)

A production-shaped, one-command stack: filex + **PostgreSQL** (database) +
**Redis** (queue) + an **S3 server** (Versity S3 Gateway) + **Caddy** (reverse
proxy with automatic HTTPS), and optionally **ClamAV** (antivirus - the filex
image ships no scanner, so it runs as its own container under the `clamav`
profile) and an **ONLYOFFICE Document Server** (the `onlyoffice` profile).
Files in [`deploy/compose/`](../deploy/compose/).

**1. Configure.**

```bash
cd deploy/compose
cp .env.example .env
$EDITOR .env          # set domains + secrets
```

Set `FILEX_DOMAIN` and strong secrets (`openssl rand -hex 24`). Any
character works in `POSTGRES_PASSWORD`: the stack hands it to filex as
`FILEX_DB_PASSWORD`, apart from the connection string, and filex escapes it
there itself ([CONFIGURATION.md → The password apart from the DSN](CONFIGURATION.md#the-password-apart-from-the-dsn)).
`COMPOSE_PROFILES` picks the add-ons; the default runs draw.io and the S3
server.

> **Zero-touch config.** The admin account, SSO/LDAP/header auth, SMTP, branding
> and an initial storage can all be set through `FILEX_*` env in `.env`, so the
> stack comes up already configured (no first-run UI clicks). See
> [CONFIGURATION.md](CONFIGURATION.md) (Authentication + Zero-touch seeding) and
> the [`deploy/compose/`](../deploy/compose/) examples.

**2. DNS.** Point `FILEX_DOMAIN` (and the domain of every add-on you turned
on) at the host. Open ports **80 and 443** so Caddy can issue certificates.

**3. Launch.**

```bash
docker compose -f docker-compose.full.yml --env-file .env up -d
docker compose -f docker-compose.full.yml logs -f filex      # first-run creds
```

Caddy fetches HTTPS certs automatically; open `https://<FILEX_DOMAIN>/admin` (your
users: `https://<FILEX_DOMAIN>/drive`).

**4. Wire the bundled S3 server as a storage** (the `versitygw` profile). It
makes the bucket `FILEX_DEFAULT_STORAGE_S3_BUCKET` names (default `filex`) on
start; seed it as the default storage with Option A in `.env`, or **Storages →
Add** an S3 storage:

- endpoint `http://versitygw:7070` (filex reaches it over the internal network)
- `path_style` = true, `region` = `us-east-1` (part of the signature: `auto` is
  refused)
- `bucket` = `filex`, `prefix` = `files`
- `access_key` / `secret_key` = your `S3_ACCESS_KEY` / `S3_SECRET_KEY`

What it is, and how to move off the MinIO an older stack bundled:
[STORAGE.md → A local S3 server](STORAGE.md#a-local-s3-server).

**5. Office documents.** Install the **Office editor app** (*Admin → Apps and plugins
→ Apps*, or the [filex Apps](https://apps.filex.sh) store): Word, Excel and
PowerPoint files then open in it, in the browser, with no Document Server
([ONLYOFFICE.md → The Office editor app](ONLYOFFICE.md#the-office-editor-app)).

**Optional: an ONLYOFFICE Document Server** - the Office editor app (0.4.0)
does what one did for filex (office thumbnails, the apps' office conversions,
the older `.doc`/`.xls`/`.ppt` formats and `.csv`); connect one to edit in
it, or for the fonts added to it
([ONLYOFFICE.md → Where it differs from a Document Server](ONLYOFFICE.md#where-it-differs-from-a-document-server)). Add `onlyoffice` to `COMPOSE_PROFILES`, uncomment
`ONLYOFFICE_DOMAIN`, `FILEX_ONLYOFFICE_URL` and `ONLYOFFICE_JWT_SECRET` in
`.env` (the **`ONLYOFFICE_JWT_SECRET` must be identical** between filex and
the Document Server - the compose file already wires the same variable to
both), point `ONLYOFFICE_DOMAIN` at the host, and run the `up -d` again. The
image is pinned to the version filex is tested against (`ONLYOFFICE_IMAGE`
picks another). See
[ONLYOFFICE.md → The ONLYOFFICE Document Server](ONLYOFFICE.md#the-onlyoffice-document-server-optional)
and [STORAGE.md](STORAGE.md).

> **Want a lighter "full"?** Delete the services you don't need from the compose
> file and drop the matching `FILEX_*` env from the `filex` service - everything
> is additive.

---

## Kubernetes (Helm)

The chart is in the BRF-Tech Helm repository, published with every release. It
deploys filex with a PVC for `/data` and an Ingress, and can pull in PostgreSQL,
Redis and an S3 server (Versity S3 Gateway) as optional dependencies, and wire
filex to an ONLYOFFICE Document Server you run yourself. Office documents need
none: install the Office editor app.

```bash
helm repo add brf-tech https://helm.brf.sh
helm repo update

# Minimal: filex + SQLite + a local PVC.
helm install filex brf-tech/filex \
  --set ingress.host=files.example.com
```

The same chart is on the GitHub Container Registry, with no `helm repo add`:

```bash
helm install filex oci://ghcr.io/brf-tech/charts/filex \
  --set ingress.host=files.example.com
```

**Rolling updates.** The filex Deployment uses `Recreate` by default: on an
upgrade the old pod stops before the new one starts, a short outage. That is
the only safe choice for the default install, where `/data` is one
ReadWriteOnce volume holding the SQLite database and the search index, and
neither opens in two filex processes at once. A startup probe gives filex up
to five minutes to start (a long migration, say) before the liveness probe
counts.

`--set updateStrategy.type=RollingUpdate` keeps the old pod serving until the
new one passes its readiness probe (`maxUnavailable: 0`, `maxSurge: 1`, under
`updateStrategy.rollingUpdate`). A copy, move or delete the old pod is working on
goes on in the new one when the old one stops
([BACKEND.md → When the server stops](BACKEND.md#when-the-server-stops)). Only
when the version you update from is 0.74.3 or older may both pods work on it:
update when none is running then. Two pods then run at once, so the chart
takes it only when they can, and stops `helm install` or `helm upgrade` with
the reason otherwise:

- the database is PostgreSQL or MySQL (`postgresql.enabled=true`, or
  `database.driver` and `database.dsn`), never SQLite;
- `/data` is a volume both pods mount (`persistence.accessMode=ReadWriteMany`)
  **and** the search index is off (`extraEnv.FILEX_SEARCH_ENABLED=false`): its
  embedded store takes an exclusive file lock, so with search on the new pod
  waits at start for the old one to stop, which a rolling update never does
  first. Or each pod has a `/data` of its own (`persistence.enabled=false`),
  which is lost with the pod: the search index and thumbnails are built
  again, and the installed apps' files, the SFTP host key and an upload in
  progress are gone after an upgrade
  ([what `/data` holds](DEPLOYMENT.md#scaling--high-availability));
- a local storage keeps its files on a volume both pods mount (`nfs`,
  `hostPath`, a `pvc` with `persistence.accessMode=ReadWriteMany`, or the
  shared `/data`); an S3 storage needs nothing.

**Full stack.** `values-full.yaml`, shipped inside the chart, turns on the
bundled dependencies:

```bash
helm pull brf-tech/filex --untar          # writes ./filex/values-full.yaml
helm install filex brf-tech/filex -f filex/values-full.yaml \
  --set ingress.host=files.example.com
```

filex can start before the bundled PostgreSQL accepts connections, on the
first install above all: it waits for it up to two minutes instead of exiting
and restarting, and says so in its log (a slower cluster sets
`--set extraEnv.FILEX_DB_WAIT=5m`;
[CONFIGURATION.md → Waiting for the database](CONFIGURATION.md#waiting-for-the-database)).
The bundled PostgreSQL counts as ready only once it answers over TCP, the way
filex connects, so a pod that is still creating its database is not ready
yet. Its password, `postgresql.password`, is kept in a Secret and may hold any
character (a generated one with `/` or `+` too): the chart escapes it for
filex's connection string. Set it before the first install
(`--set postgresql.password=$(openssl rand -hex 24)`). PostgreSQL takes it
only when it creates its database, so changing it on a later upgrade changes
filex's side alone and filex can no longer sign in.
The chart allows PostgreSQL up to 15 minutes for startup and crash recovery by
default (`postgresql.startupFailureThreshold=90`, with a 10-second check
interval). For slow storage, increase that value or adjust
`postgresql.startupProbeTimeoutSeconds` when needed.

An ONLYOFFICE Document Server you run (pin `onlyoffice/documentserver:9.4.0.1`,
JWT on) is wired with `--set onlyoffice.enabled=true`,
`--set onlyoffice.url=https://office.example.com` and
`--set onlyoffice.jwtSecret=<its JWT_SECRET>`.

**Antivirus.** `--set clamav.enabled=true` runs ClamAV with the release: clamd
from the official `clamav/clamav` image, as a Deployment and the Service
`<release>-filex-clamav` on port 3310, and filex is pointed at it in daemon
mode ([PROTECTION.md](PROTECTION.md#two-ways-to-reach-clamav)). clamd answers a
minute or two after it starts, and holds its signatures in memory: give it
about 2 GiB (`clamav.resources`). To use a clamd you already run, leave it off
and set `antivirus.address` instead.

⚠ The `antivirus` values (`enabled`, `mode`, `address`) and the address the
bundled ClamAV fills in are
[seeds](CONFIGURATION.md#variables-that-seed-a-stored-setting), read at the
first start only: the switch, the mode and the address then live on
**Admin → Data protection**, and an administrator's change there is not undone
by the next `helm upgrade`. A seed fills only a setting with no stored value:
on an install whose Protection page was never saved, turning `clamav.enabled`
on is enough. Where a mode or an address is stored (saved on the page, or
seeded by an earlier value), the stored one wins and filex logs so at start.
Set the address on the Protection page, or write the chart's values over the
stored ones on purpose and restart filex (the three apply at the next start):

```bash
kubectl exec deploy/filex-filex -- filex settings reseed antivirus.enabled antivirus.mode antivirus.clamd_addr
kubectl rollout restart deploy/filex-filex
```

`filex settings reseed` takes the other seeded settings by their key too
([Writing the environment again](CONFIGURATION.md#writing-the-environment-again-filex-settings-reseed)).

**Versions.** The chart has its own version; its `APP VERSION` is the filex
release it installs (the image tag follows it unless you set `image.tag`).
Without `--version` you get the newest. To pin one, and to upgrade later with
your settings kept in a values file:

```bash
helm search repo brf-tech/filex --versions      # CHART VERSION and APP VERSION
helm install filex brf-tech/filex --version <chart version> -f my-values.yaml
helm repo update
helm upgrade filex brf-tech/filex --version <chart version> -f my-values.yaml
```

With OCI, `--version` takes the same chart version.

`helm show values brf-tech/filex` prints every setting with its comment. Key
toggles: `postgresql.enabled`, `redis.enabled`, `onlyoffice.enabled`,
`versitygw.enabled`, `clamav.enabled`, `updateStrategy.type`, `persistence.size`, `ingress.*`, `basePath`,
`trustedProxies`, `resources`. The chart's source is
[`deploy/helm/filex/`](../deploy/helm/filex/); from a checkout,
`./deploy/helm/filex` works wherever these examples say `brf-tech/filex`.

`trustedProxies` sets `FILEX_TRUSTED_PROXIES`, the proxies whose
`X-Forwarded-For` filex believes - a
[seed](CONFIGURATION.md#variables-that-seed-a-stored-setting) since 0.57:
written into the **Sign-in limits** list at the first start, so a later
`helm upgrade` that changes it needs the page or `kubectl exec <pod> --
filex settings reseed login.trusted_proxies`. Empty, it is `auto`: in a pod, the pod's own
interface subnet - a node's `/24` with flannel, the pod alone (`/32`) with
Calico or Cilium - so an ingress controller on **another node** is not trusted
and every visitor would resolve to its address. List your cluster's pod
network, keeping `auto`: `--set trustedProxies="auto, 10.244.0.0/16"` (or the
ingress controller's range); a CDN in front of the ingress is listed too. The
**Sign-in limits** page names a peer that sends forwarded addresses without
being trusted ([CONFIGURATION.md → Trusted proxies](CONFIGURATION.md#trusted-proxies)).

To serve filex under a path of the host instead of its root
(`https://files.example.com/filex/`), set `basePath`: the chart sets
`FILEX_BASE_PATH` and routes that path on the Ingress, passing it through
unchanged - don't add a rewrite/strip annotation
([Serving filex under a sub-path](DEPLOYMENT.md#serving-filex-under-a-sub-path)).
It routes the two OAuth discovery documents an MCP client asks for as well,
which come before the base: `/.well-known/oauth-*/filex`
([MCP.md → Connecting with OAuth](MCP.md#connecting-with-oauth-browser-sign-in)).

```bash
helm install filex brf-tech/filex \
  --set ingress.host=files.example.com \
  --set basePath=/filex \
  --set publicURL=https://files.example.com/filex
```

> **Zero-touch config.** Auth (OIDC/LDAP/header), the first admin, SMTP, branding
> and a default storage can all be supplied as `FILEX_*` env in the chart values,
> so a fresh release boots fully configured with no admin-UI setup. See
> [CONFIGURATION.md](CONFIGURATION.md) (Authentication + Zero-touch seeding),
> [Sign-in settings in the chart](#sign-in-settings-in-the-chart) below and
> the [`deploy/helm/filex/`](../deploy/helm/filex/) values examples.
> ⚠ The first admin (`admin.email` / `admin.password`) is a first-boot seed:
> used only when the database has no users yet; later changes are ignored, so
> fill it in before the first `helm install`, or reset the password with
> `filex admin random-password` ([First run](#first-run)). The `storage` block
> is one too: used only when the database has no storages yet; after that,
> change the storage under Admin → Storages. The pod logs a warning for each
> at every start where the database does not hold the values.

### Sign-in settings in the chart

`auth.drivers` turns the sign-in methods on (`local,oidc`, `local,ldap`,
`proxy_header`), and `auth.oidc`, `auth.ldap` and `auth.headerProxy` hold
their settings. Each key sets one environment variable, which filex reads at
every start; the same setting in `config.yaml` has the name in the middle
column. What each one does:
[CONFIGURATION.md → Authentication](CONFIGURATION.md#authentication),
[SSO.md](SSO.md#configuration-reference) and
[LDAP.md](LDAP.md#configuration---authldap).

- A block's settings are written once it is on: `auth.oidc.issuer`,
  `auth.ldap.url` or `auth.headerProxy.trustedIPs` set.
- A key left empty (`""`, or `null` for a switch) writes no variable, and
  filex's own default applies.
- A **switch** is passed as written, `true` or `false` - a YAML bool or a
  string, so `--set auth.ldap.autoCreate=false` works. `false` is written
  too: it is how a switch that is on by default is turned off. The same
  holds for every other bool of the chart (`antivirus.enabled`,
  `storage.s3.pathStyle`). Before 0.66 `auth.ldap.startTLS` and
  `auth.ldap.protocolLogin` took only the strings `"true"` and `"false"`: an
  unquoted `protocolLogin: false` was dropped, and directory passwords stayed
  open on WebDAV, SFTP and FTPS.
- `auth.ldap.groupAttr` left empty is `memberOf`, as on the Identity
  providers page; `"off"` reads no group attribute
  ([LDAP.md → Groups](LDAP.md#groups)).
- Before 0.66 the chart passed 22 of these 41 settings, and a value written
  for the others never reached the pod (GitHub #160). `extraEnv` with the
  variable itself was the way around it, and still works: a variable set in
  `extraEnv` wins over the key for it, and the Secret names it once.

| Chart key | `config.yaml` key | Environment variable |
|---|---|---|
| `auth.oidc.issuer` | `auth.oidc.issuer` | `FILEX_OIDC_ISSUER` |
| `auth.oidc.clientId` | `auth.oidc.client_id` | `FILEX_OIDC_CLIENT_ID` |
| `auth.oidc.clientSecret` | `auth.oidc.client_secret` | `FILEX_OIDC_CLIENT_SECRET` |
| `auth.oidc.redirectURL` | `auth.oidc.redirect_url` | `FILEX_OIDC_REDIRECT_URL` |
| `auth.oidc.roleClaim` | `auth.oidc.role_claim` | `FILEX_OIDC_ROLE_CLAIM` |
| `auth.oidc.adminGroup` | `auth.oidc.admin_group` | `FILEX_OIDC_ADMIN_GROUP` |
| `auth.oidc.extraScopes` | `auth.oidc.extra_scopes` | `FILEX_OIDC_EXTRA_SCOPES` |
| `auth.oidc.autoRedirect` (switch) | `auth.oidc.auto_redirect` | `FILEX_OIDC_AUTO_REDIRECT` |
| `auth.oidc.logout` | `auth.oidc.logout` | `FILEX_OIDC_LOGOUT` |
| `auth.oidc.autoCreate` (switch) | `auth.oidc.auto_create` | `FILEX_OIDC_AUTO_CREATE` |
| `auth.oidc.allowedGroups` | `auth.oidc.allowed_groups` | `FILEX_OIDC_ALLOWED_GROUPS` |
| `auth.oidc.trustEmail` (switch) | `auth.oidc.trust_email` | `FILEX_OIDC_TRUST_EMAIL` |
| `auth.ldap.url` | `auth.ldap.url` | `FILEX_LDAP_URL` |
| `auth.ldap.bindDN` | `auth.ldap.bind_dn` | `FILEX_LDAP_BIND_DN` |
| `auth.ldap.bindPassword` | `auth.ldap.bind_password` | `FILEX_LDAP_BIND_PASSWORD` |
| `auth.ldap.baseDN` | `auth.ldap.base_dn` | `FILEX_LDAP_BASE_DN` |
| `auth.ldap.userFilter` | `auth.ldap.user_filter` | `FILEX_LDAP_USER_FILTER` |
| `auth.ldap.emailAttr` | `auth.ldap.email_attr` | `FILEX_LDAP_EMAIL_ATTR` |
| `auth.ldap.startTLS` (switch) | `auth.ldap.start_tls` | `FILEX_LDAP_START_TLS` |
| `auth.ldap.caFile` | `auth.ldap.ca_file` | `FILEX_LDAP_CA_FILE` |
| `auth.ldap.protocolLogin` (switch) | `auth.ldap.protocol_login` | `FILEX_LDAP_PROTOCOL_LOGIN` |
| `auth.ldap.provider` | `auth.ldap.provider` | `FILEX_LDAP_PROVIDER` |
| `auth.ldap.autoCreate` (switch) | `auth.ldap.auto_create` | `FILEX_LDAP_AUTO_CREATE` |
| `auth.ldap.allowedGroups` | `auth.ldap.allowed_groups` | `FILEX_LDAP_ALLOWED_GROUPS` |
| `auth.ldap.showRefusalReason` (switch) | `auth.ldap.show_refusal_reason` | `FILEX_LDAP_SHOW_REFUSAL_REASON` |
| `auth.ldap.groupAttr` | `auth.ldap.group_attr` | `FILEX_LDAP_GROUP_ATTR` |
| `auth.ldap.groupFilter` | `auth.ldap.group_filter` | `FILEX_LDAP_GROUP_FILTER` |
| `auth.ldap.groupBaseDN` | `auth.ldap.group_base_dn` | `FILEX_LDAP_GROUP_BASE_DN` |
| `auth.ldap.syncInterval` | `auth.ldap.sync_interval` | `FILEX_LDAP_SYNC_INTERVAL` |
| `auth.ldap.syncFilter` | `auth.ldap.sync_filter` | `FILEX_LDAP_SYNC_FILTER` |
| `auth.ldap.syncDisableMissing` (switch) | `auth.ldap.sync_disable_missing` | `FILEX_LDAP_SYNC_DISABLE_MISSING` |
| `auth.ldap.syncGroups` (switch) | `auth.ldap.sync_groups` | `FILEX_LDAP_SYNC_GROUPS` |
| `auth.ldap.syncGroupFilter` | `auth.ldap.sync_group_filter` | `FILEX_LDAP_SYNC_GROUP_FILTER` |
| `auth.ldap.emailDomains` | `auth.ldap.email_domains` | `FILEX_LDAP_EMAIL_DOMAINS` |
| `auth.headerProxy.trustedIPs` | `auth.header_proxy.trusted_ips` | `FILEX_HEADER_TRUSTED_IPS` |
| `auth.headerProxy.emailHeader` | `auth.header_proxy.email_header` | `FILEX_HEADER_EMAIL` |
| `auth.headerProxy.idHeader` | `auth.header_proxy.id_header` | `FILEX_HEADER_ID` |
| `auth.headerProxy.groupHeader` | `auth.header_proxy.group_header` | `FILEX_HEADER_GROUP` |
| `auth.headerProxy.adminGroup` | `auth.header_proxy.admin_group` | `FILEX_HEADER_ADMIN_GROUP` |
| `auth.headerProxy.provider` | `auth.header_proxy.provider` | `FILEX_HEADER_PROVIDER` |
| `auth.headerProxy.autoCreate` (switch) | `auth.header_proxy.auto_create` | `FILEX_HEADER_AUTO_CREATE` |
| `auth.headerProxy.allowedGroups` | `auth.header_proxy.allowed_groups` | `FILEX_HEADER_ALLOWED_GROUPS` |

An Active Directory with directory sync, from a values file:

```yaml
auth:
  drivers: "local,ldap"
  ldap:
    url: ldaps://ad.example.com
    bindDN: "CN=filex svc,CN=Users,DC=example,DC=com"
    bindPassword: change-me-ldap
    baseDN: "DC=example,DC=com"
    userFilter: "(&(objectCategory=person)(objectClass=user)(|(mail=%s)(userPrincipalName=%s)))"
    syncInterval: 6h
    autoCreate: false                 # only people who already have an account sign in
```

---

## App stores

Ready-made packages for the common home-server platforms live under
[`deploy/`](../deploy/) - each directory has a README with install steps.
All of them run the same single container (SQLite + local storage) and end at
the same [first run](#first-run).

**Set the public address on the panel.** Where the package leaves the
address people open filex at to its default (the CasaOS / ZimaOS package ships
`http://localhost:5212`), a banner says it is not set after the first
sign-in: follow its *Set it now* link (*Admin → General → Public
address*) and accept the suggested address - the one you opened the page at -
or type the one your proxy or tunnel serves. Until it is set, links in the
share dialog use the address you are signed in at, but every link filex sends
**by email** still says `http://localhost:5212`
([Public URL](CONFIGURATION.md#public-url)). Runtipi sets
`FILEX_PUBLIC_URL` from the device's own address, and a template that sets it
(Unraid's *Public URL* field, Portainer's) wins over the panel, which then
shows it read-only.

- **CasaOS / ZimaOS** - [`deploy/casaos/`](../deploy/casaos/): compose with
  the `x-casaos` store metadata (app id `sh.filex.filex`); paste it via
  *Install a customized app*.
- **Runtipi** - [`deploy/runtipi/filex/`](../deploy/runtipi/filex/): dynamic
  compose app; the install form asks for the (optional) first admin.
- **Unraid** - in **Apps** (Community Applications): search for `filex`, from
  *BRF Tech's Repository*
  ([listing](https://ca.unraid.net/apps/filex-1eb5cp21gj0b3m),
  [BRF-Tech/unraid-templates](https://github.com/BRF-Tech/unraid-templates)).
  The template is [`deploy/unraid/filex.xml`](../deploy/unraid/); map a share
  to `/srv/files` and set the Public URL (or leave it empty and set it on the
  panel).
- **Portainer** - [`deploy/portainer/`](../deploy/portainer/): App Templates
  v3 JSON; add the raw URL under *Settings → App Templates*.
- **TrueNAS** - filex is in the community train of TrueNAS Apps
  ([catalog page](https://apps.truenas.com/catalog/filex_community/)), added in
  [truenas/apps#6515](https://github.com/truenas/apps/pull/6515); the app lives
  in that repository, not under `deploy/`.

---

## Binary

filex ships as a single static binary (CGO-free) for linux/macOS/Windows ×
amd64/arm64. Download the archive for your platform from the **Releases** page,
extract, then:

```bash
./filex serve
```

Configuration is via `FILEX_*` environment variables (see
[CONFIGURATION.md](CONFIGURATION.md)) or a `config.yaml`
(`filex serve --config /path/to/config.yaml`, or the `FILEX_CONFIG` env). Data
goes to `~/.filex` by default (override with `FILEX_DATA_DIR`).

**systemd** (Linux):

```ini
# /etc/systemd/system/filex.service
[Unit]
Description=filex file manager
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=filex
ExecStart=/usr/local/bin/filex serve
Restart=on-failure
RestartSec=5s
Environment=FILEX_DATA_DIR=/var/lib/filex
Environment=FILEX_LISTEN=127.0.0.1:5212
Environment=FILEX_PUBLIC_URL=https://files.example.com

[Install]
WantedBy=multi-user.target
```

```bash
sudo useradd --system --home /var/lib/filex --create-home filex
sudo install -m 0755 filex /usr/local/bin/filex
sudo systemctl enable --now filex
```

Put it behind a reverse proxy for TLS (see [Behind a reverse proxy](#behind-a-reverse-proxy)).

**Thumbnail tools (optional).** The binary draws image, SVG, text and archive
thumbnails by itself. Video, audio, PDF and HEIC/AVIF previews need programs on
`PATH`; on Debian or Ubuntu:

```bash
sudo apt install ffmpeg ghostscript poppler-utils \
  imagemagick libheif-plugin-libde265
```

Office documents are not a program here: they are edited in the Office editor
app, and their previews and the apps' office conversions (the Convert app's
Word/Excel/PowerPoint/OpenDocument targets) come from an office engine - the
one the Office editor app brings (0.4.0), run on the server, or an ONLYOFFICE
Document Server you connect under **Office and previews**
([ONLYOFFICE.md](ONLYOFFICE.md#the-office-engine-without-a-document-server)). filex runs no LibreOffice, even one
installed on this machine.

⚠ `libheif-plugin-libde265` is the HEVC decoder a HEIC photo needs. Ubuntu
24.04's `libheif1` only *suggests* it, so `apt install imagemagick` alone
leaves ImageMagick listing HEIC and decoding none. filex checks at start by
decoding a sample: **About** then shows **HEIC photos: Not found** and the
photos are listed under **Admin → Maintenance tools → Thumbnail repair** with the package
to install. Restart filex after installing any of these. See
[thumbnails.md](thumbnails.md#generators--required-tools).

filex runs ImageMagick under its own security policy (0.63), so the system's
`/etc/ImageMagick-*/policy.xml` needs no editing; do not loosen it for filex
either: a system policy that grants back a coder, a delegate or a file
filex refuses would widen filex's, so filex then does not use ImageMagick at
all, and says why in its log (*enginebin: ImageMagick is not used*). A
hardened policy that only refuses more, or allows a few picture formats, is
fine. The same goes for a portable
ImageMagick (one that reads `policy.xml` from its working directory): install
the regular build ([CONFIGURATION.md → ImageMagick security policy](CONFIGURATION.md#imagemagick-security-policy)).
Converting PDF, PostScript, EPS or SVG to pictures needs `poppler-utils`,
`ghostscript` or `librsvg2-bin` (`rsvg-convert`): ImageMagick no longer reads
them for filex.

### Build from source

Requires Go 1.26+, Node 20+, pnpm 9+.

```bash
git clone https://github.com/BRF-Tech/filex.git
cd filex
pnpm install
pnpm run build:all      # packages -> admin UI -> embed -> Go binary
./bin/filex serve
```

`CGO_ENABLED=0` means you can cross-compile without a C toolchain
(`GOOS=linux GOARCH=arm64 go build ./backend/cmd/filex`).

---

## ARM (arm64)

Every release builds these and runs them on arm64 machines before publishing:

| | arm64 |
|---|---|
| Server + CLI binary | Linux, macOS and Windows: `filex-<os>-arm64` and the `.tar.gz` / `.zip` archives |
| Docker images (`ghcr.io/brf-tech/filex`, full and slim) | multi-arch - `docker pull` picks arm64 by itself |
| Desktop app - Linux | `filex-desktop-arm64.AppImage`, `filex-desktop-arm64.deb`, `filex-desktop-aarch64.rpm`, and the Snap Store (`sudo snap install filex-app` picks arm64) |
| Desktop app - Windows on Arm | `filex-desktop-arm64.exe` (installer) and `filex-desktop-portable-arm64.exe`; the app updates itself to the arm64 build |
| Desktop app - macOS | Apple Silicon only (no Intel build) |
| Homebrew | the CLI (`filex`) on Apple Silicon and on Linux on Arm; the desktop app (`filex-app`) on Apple Silicon |
| winget | the CLI (`BRFTech.filex`) on Windows on Arm - winget picks the arm64 build by itself |

On an Arm machine the app's *Get the desktop app* offer (and its copy in
Settings) leads with the arm64 file and the download list on
[filex.sh](https://filex.sh/#downloads) highlights it, from what the browser
reports (Chromium's client hints, Firefox's `aarch64`). A browser that does not
say (Safari, Firefox on Windows) is offered the x64 file with the arm64 one
beside it. The desktop downloads, with their links: [DESKTOP.md → Download](DESKTOP.md#download).

---

## GPU installation (for videos)

Apps that play video, such as the
[Video player](https://github.com/BRF-Tech/filex-video) app, convert a file
the browser cannot play while it plays, with filex's own ffmpeg
([CONFIGURATION.md → Streaming media](CONFIGURATION.md#streaming-media)).
That works on the processor everywhere, and slowly: a camera's 4K HEVC
10-bit 4:2:2 file is more than a small NAS processor decodes in real time.
A graphics card (GPU) decodes and encodes it in hardware. Ten seconds of
4K video converted to 1080p H.264 with the Video player's settings, on an
Intel UHD Graphics 770 and on four cores of the same machine:

| The file | On the GPU | On the processor |
|---|---|---|
| HEVC 10-bit HDR10, 24 fps, tone-mapped to SDR | 2.3 s (4.5 times real time) | 9.7 s (1.0 times) |
| HEVC 10-bit 4:2:2 HLG, 50 fps | 3.2 s (3.1 times) | |
| the same, tone-mapped (the processor does that part, at 25 fps) | 10.8 s (0.9 times) | |

**When you need it.** A file the browser plays as it is (H.264 in MP4, VP9
or AV1 in WebM, 4:2:0 HEVC where the browser has it) is streamed as it is
and needs no GPU. A conversion is needed for 4:2:2 or 10-bit H.264, 4:2:2
HEVC, ProRes, MXF, AVCHD, AVI, WMV and MPEG-2. Without a GPU the
conversion runs on the processor: the Video player then halves a frame rate
above 30 and starts at 720p, and a small processor may still fall behind on
4K HEVC.

### How filex finds the GPU

filex converts with VA-API (Intel and AMD), Intel Quick Sync (QSV) or NVIDIA
NVENC, and picks the kind itself. It runs a half-second test encode of each
kind on the first render node, `/dev/dri/renderD*`, and uses a kind only
when its test worked. The test runs once per filex process: at start when
an app that streams (`media:stream`) is installed, otherwise the first time
an app asks. So **restart filex after adding a driver or a device.** filex
writes what it found to its log, once:

```
level=INFO msg="app-plugins: media: hardware for streams" preferred=vaapi device=/dev/dri/renderD128 vaapi=available qsv=available nvenc="this ffmpeg was built without NVENC"
```

`preferred` is the kind conversions use (`none`: the processor); a kind that
is not `available` says why. `FILEX_MEDIA_RENDER_DEVICE` names another render
node (a machine with two GPUs), `off` uses none
([CONFIGURATION.md → Streaming media](CONFIGURATION.md#streaming-media)).

A GPU needs three things, on every install:

1. **its driver**, which ffmpeg loads (for VA-API, a `*_drv_video.so` in
   `/usr/lib/dri` or wherever `LIBVA_DRIVERS_PATH` says);
2. **its render node**, `/dev/dri/renderD128`, inside filex's container (or
   on its machine);
3. **permission** for filex's user to open it: root, or a member of the
   node's group (`render`, on some systems `video`).

The official image carries ffmpeg 8.1 with VA-API and QSV built in, and
**no GPU driver and no NVENC**: drivers are large, follow the GPU's
generation and change more often than filex, so you add the one your GPU
needs to an image built on ours. The slim image has no ffmpeg at all.

### Which driver

| GPU | In an image built on ours (Alpine) | Debian and Ubuntu | Kinds |
|---|---|---|---|
| Intel from Broadwell (2015) on: HD, UHD, Iris Xe, Arc, Celeron and Pentium N (N5095, N100) | `intel-media-driver onevpl-intel-gpu` | `intel-media-va-driver-non-free`, and for QSV on Ubuntu 24.04 `libvpl2 libmfx-gen1.2` | `vaapi`, `qsv` |
| Intel before Broadwell | `libva-intel-driver` | `i965-va-driver` | `vaapi` |
| AMD | `mesa-va-gallium` | `mesa-va-drivers` | `vaapi` |
| NVIDIA | not possible in the image, see [NVIDIA](#gpu-with-nvidia) | see [NVIDIA](#gpu-with-nvidia) | `nvenc` |

- Quick Sync goes through oneVPL, whose Intel runtime is made for the
  graphics of Tiger Lake (11th-generation Core) and newer. On older Intel
  graphics, the N5095 among them, expect QSV's test to fail; VA-API, which
  filex prefers anyway, does the work.
- What a GPU decodes depends on its generation: `vainfo` lists it. For a
  camera's HEVC 10-bit 4:2:2, look for
  `VAProfileHEVCMain422_10 : VAEntrypointVLD`. Intel decodes no 4:2:2 or
  10-bit H.264 and no GPU decodes ProRes: the processor decodes those, and
  the GPU still scales and encodes.

### GPU with Docker

Build an image on ours with the driver. `Dockerfile.gpu`:

```dockerfile
ARG FILEX_VERSION=latest
FROM ghcr.io/brf-tech/filex:${FILEX_VERSION}
# Intel from Broadwell on: VA-API, and Quick Sync on Tiger Lake and newer.
RUN apk add --no-cache intel-media-driver onevpl-intel-gpu
# AMD instead:               RUN apk add --no-cache mesa-va-gallium
# Intel before Broadwell:    RUN apk add --no-cache libva-intel-driver
# Optional, for vainfo:      RUN apk add --no-cache libva-utils
```

```bash
docker build -t filex-gpu --build-arg FILEX_VERSION=v0.63.0 -f Dockerfile.gpu .
```

Streaming came with 0.63.0: build on that or newer. Then give the container
the render nodes with `--device /dev/dri`.

**A new install** is the [Minimal](#minimal) command with the device and
your image:

```bash
docker run -d --name filex -p 5212:5212 \
  --device /dev/dri \
  -e FILEX_PUBLIC_URL=http://localhost:5212 \
  -e FILEX_DEFAULT_STORAGE_DRIVER=local \
  -e FILEX_DEFAULT_STORAGE_PATH=/srv/files \
  -v filex-data:/data \
  -v "$PWD:/srv/files" \
  filex-gpu
```

**An install that runs already** keeps its state in its `/data` volume, so
the container is replaced, not changed: `docker inspect filex` shows the
options it runs with; `docker stop filex && docker rm filex`, then the same
`docker run` with `--device /dev/dri` added and `filex-gpu` in place of
`ghcr.io/brf-tech/filex:…`.

**Which user filex runs as** decides whether anything else is needed:

- as root, the image's default: nothing.
- with `PUID` and `PGID`: nothing. filex keeps the render node's group when
  it drops to that user, and the groups the container was started with.
- with `--user 1000:1000`: add the node's group by its number, which you
  read on the host: `--group-add "$(stat -c %g /dev/dri/renderD128)"`.
  A name (`--group-add render`) is refused: the image has no group by that
  name, and its `video` group is not the host's.

**Upgrading.** The image is yours: for each filex release, build it again
with the new `FILEX_VERSION` and replace the container as above. A tool that
pulls new images by itself (Watchtower) does not rebuild it.

**Two GPUs** (an Intel one built in and an NVIDIA card, say): on the host,
`ls -l /dev/dri/by-path` shows which `renderD` belongs to which card
(`pci-0000:00:02.0` is Intel's built-in graphics); those links are not in
the container. Pass only that node, `--device /dev/dri/renderD128`, or name
it with `-e FILEX_MEDIA_RENDER_DEVICE=/dev/dri/renderD129`.

### GPU with Docker Compose

Put `Dockerfile.gpu` (above) beside the compose file and give the `filex`
service a build, the image's name and the device:

```yaml
services:
  filex:
    build:
      context: .
      dockerfile: Dockerfile.gpu
      args:
        FILEX_VERSION: v0.63.0
    image: filex-gpu
    pull_policy: build
    devices:
      - /dev/dri:/dev/dri
    # Only with `user:` - the number from `stat -c %g /dev/dri/renderD128`:
    # group_add:
    #   - "991"
```

For the stacks in [`deploy/compose/`](../deploy/compose/), keep that block in
a file of its own, `docker-compose.gpu.yml`, and name both files: Compose
merges them, and the stack's file stays as it ships. A new stack and one
that runs already take the same command; Compose builds the image and
recreates `filex` on its volumes:

```bash
docker compose -f docker-compose.full.yml -f docker-compose.gpu.yml --env-file .env up -d --build
```

Upgrading: change `FILEX_VERSION` and run it again.

### GPU with Kubernetes (Helm)

Build the image as for [Docker](#gpu-with-docker) and push it to a registry
your cluster pulls from:

```bash
docker build -t registry.example.com/filex-gpu:v0.63.0 --build-arg FILEX_VERSION=v0.63.0 -f Dockerfile.gpu .
docker push registry.example.com/filex-gpu:v0.63.0
```

The chart's `gpu` block, off by default, does the rest:

```yaml
# gpu-values.yaml
image:
  repository: registry.example.com/filex-gpu
  tag: v0.63.0
gpu:
  enabled: true
```

```bash
helm upgrade --install filex brf-tech/filex -f my-values.yaml -f gpu-values.yaml
```

- `gpu.enabled` asks for one `gpu.intel.com/i915`, the resource Intel's
  [GPU device plugin](https://github.com/intel/intel-device-plugins-for-kubernetes)
  offers: the plugin puts the node's render node in the pod, and the
  scheduler places it on a node that has one. For AMD's device plugin set
  `gpu.resources` to `{amd.com/gpu: 1}`.
- A generic device plugin does the same for any GPU, again without
  privilege: [generic-device-plugin](https://github.com/squat/generic-device-plugin)
  or [smarter-device-manager](https://gitlab.com/arm-research/smarter/smarter-device-manager),
  set up to offer only the `/dev/dri/renderD*` nodes, under the resource
  name its configuration gives (`devic.es/…`, `smarter-devices/renderD128`); put that
  name in `gpu.resources`. Not measured for this guide. Kubernetes' Dynamic
  Resource Allocation (DRA), with a GPU driver that supports it, is the newer
  way to hand a pod a device; the chart has no block for it yet.
- As root (the default) or with `PUID`/`PGID` in `extraEnv`, filex opens the
  node by itself. With `podSecurityContext.runAsUser`, list the node's group
  number in `gpu.supplementalGroups`.
- `gpu.renderDevice` sets `FILEX_MEDIA_RENDER_DEVICE` for a node with two
  GPUs.

**`gpu.devicePath`, the last resort.** Without any device plugin,
`gpu.devicePath: /dev/dri` mounts the node's directory. A container opens a
device mounted so only when it is privileged, so the chart then runs filex
**privileged** (a `securityContext.privileged: false` of yours is kept, and
the node then cannot be opened). A privileged container sees the node's
devices, and if filex also runs as root in it, a code execution flaw in a
media engine (ffmpeg, ImageMagick) is root on the node. So with
`devicePath`, run filex as another user: `PUID`/`PGID` in `extraEnv`, or
`podSecurityContext.runAsUser` with the node's render group number in
`gpu.supplementalGroups`; the install notes warn when it runs as root.
Keep the pod on the GPU's node with `nodeSelector`. Namespaces that enforce
the Pod Security Standards' `baseline` or `restricted` level refuse a
privileged pod. The chart accepts only `/dev/dri` or a path under it, for
`gpu.devicePath` and `gpu.renderDevice` alike.

Check it (release `filex`) with
`kubectl logs deploy/filex-filex | grep "hardware for streams"`; the
install notes print the same command with your release's name.

### GPU with the binary (Linux)

Install the driver on the machine. filex runs the `ffmpeg` it finds on
`PATH`, and the `ffprobe` beside it (or on `PATH`); there is no setting that
names another one.

```bash
# Debian and Ubuntu, Intel from Broadwell on (Debian: enable the non-free component)
sudo apt install ffmpeg vainfo intel-media-va-driver-non-free
sudo apt install libvpl2 libmfx-gen1.2         # Quick Sync on Ubuntu 24.04, Tiger Lake and newer
# Debian and Ubuntu, AMD
sudo apt install ffmpeg vainfo mesa-va-drivers
```

```bash
# Fedora: through RPM Fusion (Fedora's own ffmpeg-free and Mesa leave H.264 and HEVC out)
sudo dnf swap ffmpeg-free ffmpeg --allowerasing
sudo dnf install libva-utils intel-media-driver intel-vpl-gpu-rt   # Intel (older: libva-intel-driver)
sudo dnf install libva-utils mesa-va-drivers-freeworld             # AMD
# Arch
sudo pacman -S ffmpeg libva-utils intel-media-driver vpl-gpu-rt    # Intel (older: libva-intel-driver)
sudo pacman -S ffmpeg libva-utils mesa                             # AMD (Mesa carries the VA-API driver)
```

The package names are the distributions' own (Debian 12, Ubuntu 24.04,
Fedora 41 with RPM Fusion, Arch); the Debian and Ubuntu ffmpeg packages
were checked to carry VA-API, QSV and NVENC.

Then let filex's user open the render node, either way:

```bash
sudo usermod -aG render filex                  # the node's group: stat -c %G /dev/dri/renderD128
```

```ini
# or in /etc/systemd/system/filex.service, [Service]
SupplementaryGroups=render
```

Check as that user, then restart filex and read its log:

```bash
sudo -u filex vainfo --display drm --device /dev/dri/renderD128   # names the driver and what it decodes
sudo systemctl restart filex
journalctl -u filex | grep "hardware for streams"
```

To have filex run another ffmpeg (a newer one, or one with NVENC), put its
directory first on the service's `PATH`:
`Environment=PATH=/opt/ffmpeg/bin:/usr/local/bin:/usr/bin:/bin`.

### GPU with NVIDIA

An NVIDIA card converts through NVENC, with CUDA; it needs no render node,
only NVIDIA's own driver and an ffmpeg built with NVENC.

- **Docker and Kubernetes: not supported.** The image's ffmpeg (Alpine) is
  built without NVENC and CUDA, and NVIDIA's container toolkit brings glibc
  libraries an Alpine image cannot load. No package added to an image built
  on ours changes that; the log line says
  `nvenc="this ffmpeg was built without NVENC"`.
- **The binary on Linux**: install NVIDIA's driver with its video encoding
  library (`nvidia-smi` lists the card; on Ubuntu the library is
  `libnvidia-encode-*`, which a compute-only install leaves out) and an
  ffmpeg with NVENC, such as Debian's or Ubuntu's `ffmpeg` package, and
  restart filex. The test needs no group: NVIDIA's device files are open to
  every user. Debian's and Ubuntu's `ffmpeg` carry `h264_nvenc` and `cuda`;
  an NVENC conversion on Linux has not been measured yet (the machine at
  hand had the compute-only driver, and the log said
  `Cannot load libnvidia-encode.so.1`).
- **The binary on Windows**: see below.

filex tries VA-API and QSV before NVENC, so on a machine whose built-in
Intel graphics also work, conversions use those. To have the NVIDIA card do
them, set `FILEX_MEDIA_RENDER_DEVICE=off`: VA-API and QSV are then off and
NVENC, which needs no render node, is still tried.

### GPU on Windows and macOS

filex opens VA-API and Quick Sync only through a Linux render node; it does
not use Windows' Direct3D video or macOS' VideoToolbox. The log line then
says `VA-API and Quick Sync work on Linux only`.

- **Windows, NVIDIA**: NVENC works. Put an ffmpeg built with NVENC on `PATH`
  (the "full" builds from gyan.dev or BtbN carry it) with `ffprobe.exe`
  beside it, and restart filex. Measured on Windows 11 with a GeForce RTX
  4080 and gyan.dev's ffmpeg 9.0.1: filex's own test logged
  `preferred=nvenc nvenc=available`, and the options a conversion adds
  (`-hwaccel cuda` with `scale_cuda` and `h264_nvenc`) ran. A whole stream
  through filex on Windows has not been tried yet.
- **Windows, Intel or AMD**: not supported yet; conversions run on the
  processor.
- **macOS**: not supported yet; conversions run on the processor.

The [desktop app](DESKTOP.md) converts nothing: the server does.

### GPU with an app store install

The store packages run the official image, so they need your image (built
as for [Docker](#gpu-with-docker) and pushed to a registry the box pulls
from) and the device. Where the store lets you change both:

- **Unraid**: the host needs its GPU driver loaded so that `/dev/dri`
  exists. Edit the filex container: **Repository** becomes your image, and
  **Add another Path, Port, Variable, Label or Device** → *Device*,
  `/dev/dri`. The template's `PUID` 99 and `PGID` 100 need nothing more.
- **CasaOS and ZimaOS**: the app's settings, **Docker Image** your image
  and under **Devices** `/dev/dri` on both sides.
- **Portainer**: a container's **Duplicate/Edit**, the image yours and
  under *Advanced container settings → Runtime & Resources → Devices*
  `/dev/dri` on both sides; a stack takes the Compose block above.
- **Runtipi**: Runtipi's own way to change an app, a
  `docker-compose.yml` in `user-config/<app store>/filex/` (`migrated` is
  the default store's name), with the image and the device, then the app
  stopped and started:

  ```yaml
  services:
    filex:
      image: registry.example.com/filex-gpu:v0.63.0
      devices:
        - /dev/dri:/dev/dri
  ```
- **TrueNAS**: the community app has no GPU field; install filex as a
  custom app from YAML with the [Compose](#gpu-with-docker-compose) block.

### When the GPU is not used

The log line names the reason for each kind:

| The log says | Why, and what to do |
|---|---|
| `no render node in this container` | `--device /dev/dri` (Compose `devices:`) is missing, or the host has no GPU driver loaded: `ls /dev/dri` on the host lists nothing. |
| `the trial encode failed: ... Failed to initialise VAAPI connection: -1 (unknown libva error)` | ffmpeg found no driver: the official image (it has none), or a driver for another generation. `ls /usr/lib/dri` in the container lists the drivers. `-e LIBVA_MESSAGING_LEVEL=2` makes libva say which one it tried (`va_openDriver() returns -1`). |
| `the trial encode failed: ... No VA display found for device /dev/dri/renderD128.` | filex may not open the node. With `--user`, the node's group number is missing (see *Which user* above). In Kubernetes with `gpu.devicePath`, the container is not privileged (a `securityContext.privileged: false` of yours is kept; the install notes warn); use a device plugin instead. `docker exec filex sh -c 'ls -ln /dev/dri; grep Groups /proc/$(pidof filex)/status'` shows the node's group and filex's groups. |
| `this ffmpeg was built without NVENC` | the official image, always: see [NVIDIA](#gpu-with-nvidia). |
| `the trial encode failed: ... Cannot load libcuda.so.1` | NVENC: no NVIDIA driver on this machine. On a machine without an NVIDIA card this is expected and harmless. |
| `the trial encode failed: ... Cannot load libnvidia-encode.so.1` | NVENC: the NVIDIA driver is installed without its video encoding library, as a compute-only install is (Ubuntu's `libnvidia-compute-*`); add the encoding library of the same version (Ubuntu: `libnvidia-encode-*`). |

- **The wrong Intel driver.** iHD (`intel-media-driver`) drives Broadwell
  and newer, i965 (`libva-intel-driver`) the older ones. With both
  installed, libva picks; `LIBVA_DRIVER_NAME=iHD` (or `i965`) decides.
- **VA-API works and QSV does not** on an Intel GPU older than Tiger Lake:
  expected (see [Which driver](#which-driver)); filex uses VA-API.
- **HDR in HLG** (most cameras and phones) is tone-mapped to SDR on the
  processor, whatever the GPU: VA-API's tone-mapping takes HDR10 only. The
  GPU still decodes, scales and encodes.
- **Nothing changed after the fix**: the test runs once per process;
  restart filex.

**What was measured for this guide** (Intel UHD Graphics 770 with Docker
29; filex's own test, the trial commands and `vainfo`): the Dockerfile and
the Compose block above as written; root, `PUID`/`PGID` (1000:1000 and
Unraid's 99:100) and `--user` with `--group-add`, each opening the node, and
`--user` without it failing with the message in the table; HEVC 10-bit
4:2:2 decoded on the GPU; Ubuntu 24.04's packages for the binary, as a user
in the render group and as one without; the AMD and pre-Broadwell packages
installing (not run on such a GPU); NVENC on Windows 11 (see
[Windows and macOS](#gpu-on-windows-and-macos)). Not measured: an AMD GPU,
NVENC on Linux, Kubernetes on a real cluster (the chart's output was
checked with `helm template`), the app store screens, Fedora and Arch, and
a whole stream through filex on Windows.

---

## First run

On the very first start (empty user table) filex creates an admin account and
prints the password **once**:

```
  ─── First run detected ─────────────────────────────────────
  Admin user created:
    Email:     admin@local
    Password:  <generated 16-char password>
  Saved to:  <data-dir>/.first-run.txt (mode 0600, shown ONCE)
  Change at: /admin/dashboard?settings=1
```

The account's username is **`admin`**, whatever its email: the SFTP, FTPS and
sign-in forms accept either. `admin` is reserved - no other account can take
it, and a later account whose email starts with `admin@` becomes `admin2`.
(Installs created before v0.43.0 keep the name their first administrator
already has, usually `admin2`.)

That last line is a deep link, not a page: the account fields live in the
**user-settings dialog** behind the avatar menu, and a dialog has no address of
its own to print. Sign in at `…/admin`, open it, and change the password under
**Account**. Lost the password? Reset from the CLI:

```bash
filex admin random-password --email admin@local
# in Docker:      docker exec filex filex admin random-password --email admin@local
# in Kubernetes (release "filex"):  kubectl exec deploy/filex-filex -- filex admin random-password --email admin@local
```

The account is signed out of every browser, phone and computer; API keys and SSH
keys made by hand keep working, and the command says how many there are. So does
a computer the desktop app was connected on before 0.49: it is one of the API keys
counted. When somebody else may have those keys, add `--end-all-access`: it deletes
the account's API keys, connected apps, SSH keys, S3 keys and NFS exports too.

Lost the authenticator? A recovery code signs you in in its place, and another one turns
two-factor off in **user settings → Security** so that you can set it up again: each
works once, so this takes two. With fewer left, another administrator turns
two-factor off in **Admin → Users → Reset two-factor**; with nobody left to do
it, `filex admin reset-2fa --email admin@local` does it on the server.

⚠ **`FILEX_ADMIN_EMAIL` and `FILEX_ADMIN_PASSWORD` (the Helm chart's
`admin.email` / `admin.password`) are a first-boot seed:** used only when the
database has no users yet; later changes are ignored. Set before the first
start, the banner names that e-mail, and for a password given this way it says
`Password: (from FILEX_ADMIN_PASSWORD)`. Set afterwards (the chart's `admin`
block uncommented after the install, say), they change nothing: the account is
still `admin@local` with the password the first start printed, and signing in
with the new values is refused. filex logs a warning about it at every start
until the database holds them; set the password with the command above, which
also creates the administrator when no account has that e-mail. The warning
carries `database_set_up_at`, when the database's first administrator was
made: if you did set the values before installing and that date is older than
the install, the database is not new - its volume was kept from an earlier
install (a PostgreSQL volume reused under the same namespace and claim name,
say), and the first start of this one found its accounts already there.

The default storage (`FILEX_DEFAULT_STORAGE_*`, the chart's `storage` block)
is a first-boot seed the same way: created only when the database has no
storages yet. On a database kept from an earlier install the storage is that
install's (an S3 storage with another endpoint and keys, say), and filex logs
`seed storage: FILEX_DEFAULT_STORAGE_* ignored`, with the same
`database_set_up_at`, at every start where no storage has the values; change
the storage under **Admin → Storages**
([CONFIGURATION.md → Zero-touch seeding](CONFIGURATION.md#zero-touch-seeding)
says which values count).

**Set the public address** if you did not give `FILEX_PUBLIC_URL`: the banner
on every admin page links to *Admin → General → Public address*,
which suggests the address you are signed in at; one click saves it
([Public URL](CONFIGURATION.md#public-url)).

Enable TOTP 2FA per user under **user settings → Security**. Add SSO/LDAP via
[SSO.md](SSO.md) / [CONFIGURATION.md](CONFIGURATION.md). On a binary install,
people can also sign in with the Windows or Linux account of the machine filex
runs on ([OS-LOGIN.md](OS-LOGIN.md); the Linux one is not for Docker). Wrong
passwords are limited from the first start - put your own address on the
allow-list before you need it
([sign-in attempt limits](CONFIGURATION.md#sign-in-attempt-limits)).

**More people.** Add accounts on **Admin → Users**, let an identity provider
open them at a first sign-in, or let people sign up on the sign-in page
(off by default; with an administrator's approval and an email confirmation by
default). A new storage is closed to everybody but the administrators, so
choose on **Admin → General → New accounts** what an account filex
opens by itself starts with - a group, a storage or a folder - or a newcomer
sees an empty page ([RBAC.md → What a new account starts
with](RBAC.md#what-a-new-account-starts-with)). The same card holds the storage
quota every new account starts with, unlimited until you set one
([QUOTAS.md](QUOTAS.md#the-quota-a-new-account-starts-with)).

---

## Behind a reverse proxy

filex serves everything from **one origin** on port `5212` - the SPA, the API,
public share (`/s/…`) and file-drop (`/d/…`) pages, `/embed.js`, the realtime
WebSocket at `/api/ws`, `/healthz`.
Forward `/` to `filex:5212` and:

- set `FILEX_PUBLIC_URL` to the external `https://…` URL (or set it on the
  panel: *Admin → General → Public address*),
- pass the real client IP (`X-Real-IP` / `X-Forwarded-For`) - used for audit,
  file-drop rate limiting and the sign-in attempt limit, and believed only from
  a trusted proxy (`FILEX_TRUSTED_PROXIES`; by default `auto`: this machine
  and, in a container, the other containers on its network - list a proxy on
  the host in front of the container, on another machine, or a CDN in front of
  your proxy; since 0.57 the variable seeds the **Sign-in limits** list at
  the first start, and that list wins after it -
  [Trusted proxies](CONFIGURATION.md#trusted-proxies)),
- allow large bodies (e.g. `5G`) and long timeouts for uploads,
- allow WebSocket/SSE upgrades - `/api/ws` (the socket an open explorer runs
  on; blocked, it silently falls back to re-listing every 12 s) and the MCP
  stream at `/api/ai/mcp` - and pass the real `Host` header, because the
  same-origin upgrade is origin-checked,
- enable gzip for the admin SPA.

The bundled Caddy config ([`deploy/compose/Caddyfile`](../deploy/compose/Caddyfile))
already does all of this; an nginx example is in [DEPLOYMENT.md](DEPLOYMENT.md).

**Under a path instead of a host of its own** - `https://example.com/filex/` -
set `FILEX_PUBLIC_URL=https://example.com/filex` (its path becomes the base, or
set `FILEX_BASE_PATH=/filex`) and have the proxy forward `/filex/…` **with the
path unchanged**: Caddy `handle`, not `handle_path`. Caddy and nginx examples:
[DEPLOYMENT.md → Serving filex under a sub-path](DEPLOYMENT.md#serving-filex-under-a-sub-path).

---

## Data & backup

Everything filex owns lives under `FILEX_DATA_DIR` (`/data` in Docker):

- `instance.sqlite` - the database (unless you use PostgreSQL/MySQL),
- `search.bleve/` - the full-text index (rebuildable),
- `thumbs/` - the thumbnail cache (regenerable; released when a file is purged,
  and swept for orphans every `FILEX_THUMBS_SWEEP_INTERVAL`),
- `cache/` - the read cache for slow storages (disposable),
- `uploads/` - staging for chunked and resumable uploads. ⚠ Until a transfer
  commits, this is the file's only copy - it is not disposable while one is in
  flight,
- `ssh/` and `ftps/` - the SFTP host keys and the FTPS self-signed certificate,
  generated on the first boot that enables those listeners. Regenerable, but
  regenerating them is a **changed host key**: every client that has connected
  before refuses the next connection until somebody clears it,
- `plugins/`, `dav/` - installed storage-plugin binaries and the WebDAV lock
  store,
- `.first-run.txt` - the initial admin secret.

Back up the **database** (the SQLite file, or your Postgres), your **storage
backends**, and ⚠⚠ **`FILEX_SECRET_KEY`** if you set one - it seals the S3
access keys, so a restored database without the matching key has access keys
that no longer verify. See
[Backup & restore](DEPLOYMENT.md#backup--restore). The search index and
thumbnail cache can be rebuilt (`POST /api/admin/search/rebuild`,
`filex thumb backfill`), so backing them up is optional.

---

## Upgrading

Pull the new image (or binary) and restart - **migrations run automatically on
startup**. Back up the database first. To roll a schema back one step manually:
`filex migrate down`.

⚠ **A Compose stack or Helm release that bundled MinIO** (before 0.50): the
bundled S3 server is now Versity S3 Gateway, and MinIO's data has to be copied
across. Nothing is deleted for you, and the chart refuses to render until you
have kept the old volume - follow
[STORAGE.md → Moving off the bundled MinIO](STORAGE.md#moving-off-the-bundled-minio)
before you upgrade.

---

## Nightly builds

To try what the next release brings before it ships:

```bash
docker pull ghcr.io/brf-tech/filex:nightly              # the server, the newest
docker pull ghcr.io/brf-tech/filex:nightly-20261014     # one night's, kept
sudo snap install filex-app --edge                      # the desktop app (x64 and arm64)
```

The desktop app of the same night, for Windows (x64, arm64), macOS and Linux
(AppImage, `.deb`, `.rpm`; x64 and arm64), is at
**[filex.sh/nightly](https://filex.sh/nightly/)**: the night, the commit, a
download per platform and the checksums. The last nights are kept as OCI
artifacts:

```bash
oras pull ghcr.io/brf-tech/filex-desktop-nightly:nightly            # the newest night's packages
oras pull ghcr.io/brf-tech/filex-desktop-nightly:nightly-20261014   # one night's
```

A nightly is the tip of the source on a night it changed, pushed to this
repository's `nightly` branch (one commit on top of `main`, replaced every
night) and built only once the full test matrix passed on it there - every
suite, every browser: the server image (the full one, x64), the snaps on the
Snap Store's `edge` channel ([DESKTOP.md → The Snap Store's channels](DESKTOP.md#the-snap-stores-channels))
and the desktop packages, all made from that commit. The desktop
packages are not signed: Windows SmartScreen and macOS Gatekeeper warn
before they open one (on macOS: right-click the app, *Open*).

**Which commit it is**, read off the image itself:

```bash
docker run --rm --entrypoint /usr/local/bin/filex ghcr.io/brf-tech/filex:nightly --version
docker inspect --format '{{json .Config.Labels}}' ghcr.io/brf-tech/filex:nightly
```

The version is the next minor as a pre-release, with the night and the commit
(`0.62.0-nightly.20261119+1a2b3c4d`); the admin panel's *About* shows it too,
and so does filex.sh/nightly (the desktop packages and the snap carry the
same, cut to the Snap Store's 32 characters when it is longer). The
labels say the same commit (`org.opencontainers.image.revision`, on the
`nightly` branch that night), the public commit it was made on
(`sh.filex.nightly.public-base`: a nightly is that commit of `main` plus what
[CHANGELOG.md](../CHANGELOG.md) lists under *Unreleased*) and the test run
that passed it (`sh.filex.nightly.tests`).

> ⚠ **Not supported, and not for the data you keep.** A nightly may carry a
> database migration the release it is heading for still changes, and a
> release's own migration may not run cleanly over it: going from a nightly
> back to a release is not a supported path. Run it on a copy - a fresh
> volume, or a backup restored for the purpose ([Data & backup](#data--backup)).
> An instance on a nightly is offered the release it leads to when that ships
> (the version sorts below it, [UPDATES.md](UPDATES.md)); a newer nightly is
> a `docker pull` of `:nightly` again. A desktop app from filex.sh/nightly does
> not update itself to the next nightly: download the next one.

---

## See also

- [CONFIGURATION.md](CONFIGURATION.md) - every `FILEX_*` variable
- [STORAGE.md](STORAGE.md) · [SSO.md](SSO.md) · [ONLYOFFICE.md](ONLYOFFICE.md)
- [DEPLOYMENT.md](DEPLOYMENT.md) - reverse proxy, HTTPS, scaling, backup
