<div align="center">

# Ritta 2.0

**A centrally-configured, SSH-powered deployment tool built with Go.**

Deploy your applications to any remote Linux server simply and repeatably.

[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go)](https://golang.org/)
[![Version](https://img.shields.io/badge/Release-v2.0.1-blue.svg)](https://github.com/Ermi9s/Ritta/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Contributor Covenant](https://img.shields.io/badge/Contributor%20Covenant-2.1-4baaaa.svg)](CODE_OF_CONDUCT.md)

<p align="center">
  <img src="asset/ritta(transparent).png" alt="Ritta Demo" width="800" />
</p>

</div>

---

## Table of Contents

- [How Ritta Works](#how-ritta-works)
- [Setup Guide](#setup-guide)
  - [Prerequisites](#prerequisites)
  - [Installation](#installation)
  - [Step-by-Step Setup](#step-by-step-setup)
- [Environments (`--env`) & Credentials](#environments---env--credentials)
  - [How `--env` Works (`all`, `staging`, `production`)](#how---env-works-all-staging-production)
  - [Variable Expansion & `.env.deploy`](#variable-expansion--envdeploy)
- [CLI Reference](#cli-reference)
- [Configuration Reference (`rittaConfig.yaml`)](#configuration-reference-rittaconfigyaml)
- [Contributing & License](#contributing--license)

---

## How Ritta Works

Ritta runs from your local machine (or CI) over SSH with **no agent or daemon required on the server**. When you run `ritta deploy`, it executes these steps in order:

1. **Connect & Lock:** Connects via SSH (key auth) and acquires a remote lock (`/tmp/ritta-<hash>.lock`) so two deployments cannot overlap.
2. **Setup Script:** Uploads and runs `rittaScript.sh` with `sudo` to install server dependencies (`git`, `nginx`, `certbot`, etc.).
3. **Source:** Clones/pulls your `git` branch (or verifies an `existing` remote directory).
4. **Files & Env:** Uploads configured `file` entries (and `.env` files if `--scan-env` is set) via SFTP.
5. **Build & Run:** Runs your `build.command`, then starts `run.command` (automatically wrapping non-daemon commands in `nohup`).
6. **Health Check:** Polls `health.command` until it succeeds. If `build`, `run`, or `health` fails on a Git deploy, Ritta **rolls back** to the previous commit.
7. **TLS (Let's Encrypt):** If `tls` is configured, temporarily bootstraps HTTP challenge blocks so Certbot can issue certificates via `/var/www/certbot`.
8. **Nginx Sync:** Uploads `deploy/nginx/conf.d/*.conf` and matching `deploy/nginx/sites-available/*.conf` files, symlinks them to `sites-enabled/`, validates with `nginx -t` (reverting symlinks on failure), and reloads Nginx.

---

## Setup Guide

### Prerequisites

- **Local:** Go **1.22+** (only if building from source)
- **Remote Server:** Linux (Ubuntu/Debian recommended), SSH key access, and `sudo` or `root` privileges

### Installation

Download a binary from [Releases](https://github.com/Ermi9s/Ritta/releases), or build from source:

```bash
git clone https://github.com/Ermi9s/Ritta.git
cd Ritta
go build -o bin/ritta cmd/main.go
sudo cp bin/ritta /usr/local/bin/ritta
```

### Step-by-Step Setup

#### 1. Initialize your project

```bash
ritta init
```

This creates:
- `rittaConfig.yaml` — central deployment configuration
- `rittaScript.sh` — remote server setup script
- `deploy/.env.deploy.example` — server credentials template
- `deploy/nginx/conf.d/global.conf` — shared Nginx settings (rate limits, WebSocket map)
- `deploy/nginx/sites-available/app.example.com.conf` — starter Nginx site config

#### 2. Add server credentials

```bash
cp deploy/.env.deploy.example .env.deploy
```

Fill in `.env.deploy` (automatically added to `.gitignore` by `ritta init`):

```env
VPS_HOST=203.0.113.10
VPS_USER=root
VPS_PORT=22
VPS_KEY=~/.ssh/id_ed25519
```

#### 3. Configure `rittaConfig.yaml`

```yaml
local_project_root: ./
remote_project_root: /srv/myapp
deploy_dir: ./deploy

setup_config:
  script: ./rittaScript.sh

source:
  type: git # or "existing" if the code is already on the server
  repository: "git@github.com:you/myapp.git"
  branch: main

server:
  host: ${VPS_HOST}
  user: ${VPS_USER:-root}
  port: ${VPS_PORT:-22}
  key: ${VPS_KEY}

build:
  command: "npm ci && npm run build"

run:
  command: "pm2 start dist/index.js --name myapp"

health:
  command: "curl -sf http://localhost:3000/health"

proxy:
  provider: nginx

domains:
  - host: app.example.com
    port: 3000
    tls: true
    env: production

tls:
  provider: letsencrypt
  email: admin@example.com
```

#### 4. Configure Nginx (choose one option)

* **Option A — Write or edit configs yourself:**
  Edit or replace files in `deploy/nginx/sites-available/` directly.
* **Option B — Generate configs from `rittaConfig.yaml`:**
  Add your `domains` (host, port, `tls`, `env`) in `rittaConfig.yaml` and run:
  ```bash
  ritta nginx generate rittaConfig.yaml
  ```
  This creates `deploy/nginx/sites-available/<host>.conf` (or `<host>.staging.conf` when `env: staging`), removes `app.example.com.conf`, and skips existing files unless `--force` is passed.

#### 5. Validate and Deploy

```bash
ritta validate rittaConfig.yaml
ritta deploy rittaConfig.yaml
```

To update **only** Nginx configs later without rebuilding or restarting your app:

```bash
ritta nginx sync rittaConfig.yaml
```

---

## Environments (`--env`) & Credentials

### How `--env` Works (`all`, `staging`, `production`)

The `--env` flag on `ritta deploy` and `ritta nginx sync` controls **which site configs in `deploy/nginx/sites-available/*.conf` are uploaded and enabled** on the remote server:

| Flag | Which `sites-available/*.conf` files are synced & enabled | Use case |
|:-----|:----------------------------------------------------------|:---------|
| `--env all` *(default)* | **All** `.conf` files in `deploy/nginx/sites-available/` | Single-environment servers or syncing everything at once |
| `--env staging` | **Only** files whose name contains `staging` (e.g. `api.example.com.staging.conf`, `staging.app.conf`) | Deploying/updating only staging virtual hosts |
| `--env production` *(or `prod`)* | **Only** files whose name does **not** contain `staging` (e.g. `app.example.com.conf`) | Deploying/updating production virtual hosts without touching staging |

> [!NOTE]
> `conf.d/*.conf` (like `global.conf`) is always synced regardless of `--env`. When using `ritta nginx generate`, any domain with `env: staging` whose host doesn't already contain `"staging"` is automatically written as `<host>.staging.conf` so `--env` filtering works out of the box.

### Variable Expansion & `.env.deploy`

`rittaConfig.yaml` expands `${VAR}` and `${VAR:-default}` using the first value found in this order:
1. Shell environment variables
2. `.env.deploy` in the project root
3. `deploy/.env.deploy`
4. `.env` in the project root
5. Built-in fallbacks (`VPS_HOST` → `SERVER_HOST`, `VPS_KEY` → `SERVER_SSH_KEY_PATH`)

---

## CLI Reference

| Command | Description | Key Flags |
|:--------|:------------|:----------|
| `ritta init [path]` | Scaffolds `rittaConfig.yaml`, `rittaScript.sh`, and `deploy/` | `-p, --path`, `-d, --dir` |
| `ritta validate [path]` | Validates `rittaConfig.yaml` before deploying | `-f, --file`, `-p, --path` |
| `ritta deploy [path]` | Runs the full remote deployment pipeline | `-f, --file`, `--env` (`all`\|`staging`\|`production`), `-s, --scan-env` |
| `ritta nginx generate [config]` | Generates `deploy/nginx/sites-available/*.conf` from `domains` | `-f, --force` |
| `ritta nginx sync [config]` | Syncs, tests (`nginx -t`), and reloads remote Nginx configs | `--env` (`all`\|`staging`\|`production`) |

---

## Configuration Reference (`rittaConfig.yaml`)

| Field | Required | Default | Description |
|:------|:--------:|:-------:|:------------|
| `local_project_root` | ✅ | `.` | Local project root |
| `remote_project_root` | ✅ | — | Remote destination path on the server |
| `deploy_dir` | ❌ | `./deploy` | Local directory for Nginx configs & `.env.deploy.example` |
| `setup_config.script` | ❌ | `./rittaScript.sh` | Remote bootstrap script run with `sudo` |
| `source.type` | ✅ | — | `"git"` or `"existing"` |
| `source.repository` | If `git` | — | Git repository URL |
| `source.branch` | If `git` | `main` | Git branch to deploy |
| `server.host` | ✅ | — | Server IP or hostname |
| `server.user` | ✅ | `root` | SSH user (prompts for `sudo` password if not `root`) |
| `server.port` | ❌ | `22` | SSH port |
| `server.key` | ✅ | `~/.ssh/id_ed25519` | Path to local SSH private key |
| `file` | ❌ | `[]` | List of `{from, to}` paths to copy via SFTP |
| `build.command` | ❌ | `""` | Remote build command |
| `run.command` | ✅ | `""` | Remote start command |
| `health.command` | ❌ | `""` | Remote health check command |
| `proxy.provider` | ❌ | `""` | Reverse proxy provider (`nginx`) |
| `domains` | ❌ | `[]` | List of `{host, port, tls, env}` entries |
| `tls.provider` | ❌ | `""` | TLS provider (`letsencrypt` / `certbot`) |
| `tls.email` | ❌ | `""` | Email for Let's Encrypt registration |

---

## Contributing & License

Contributions are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md).
Released under the [MIT License](LICENSE).
