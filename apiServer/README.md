# opensync public API

The standalone Go service publishes release metadata for opensync updates and collects anonymous totals for synchronized files and bytes.

## Run locally

From the repository root, run these PowerShell commands on first setup.

```powershell
New-Item -ItemType Directory -Force data | Out-Null
Copy-Item -LiteralPath apiServer/config.example.yaml -Destination data/config.yaml
go run ./cmd/opensync-api --config data/config.yaml
```

The sample listens on `0.0.0.0:8030`. Open `http://127.0.0.1:8030/health` to check the service. To bind only to the local machine, set `server.host` to `127.0.0.1` before starting it.

## Publish release metadata

Place the release workflow's `latest.json`, `auth.json` (stable builds), and `auth-dev.json` (development builds) in `release-metadata/` beside the configuration file. With the default layout, this is `data/release-metadata/`. Restart the service after replacing the files. The index at `/` links to all three documents. If a file is missing, the service starts and serves an empty manifest for that endpoint.

## Anonymous statistics

Clients submit file and byte counts to `POST /v1/stats`. Use `GET /v1/stats` to read the aggregate totals. The service saves them in `sync-stats.db` beside the configuration file, so its account needs write access to that directory.
