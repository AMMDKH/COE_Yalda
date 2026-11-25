# venedikgames-website

Landing page and community backend for *Battle of Empires* (نبرد امپراتوری).

## Weblate (temporary, ~1 month)

Separate compose file: [`docker-compose.weblate.yml`](docker-compose.weblate.yml), deployed next to the site stack at `/opt/coe/venedik-main`. GitLab CI writes `.env.weblate` from the **`WEBLATE_DOTENV`** CI/CD variable and copies it with the compose file; it does **not** run `docker compose up` for Weblate.

Set `WEBLATE_DOTENV` to the full multiline env body (same keys as the deploy kit `environment` file: `WEBLATE_*`, `POSTGRES_*`, `REDIS_*`). Behind Traefik you also need `WEBLATE_ENABLE_HTTPS=1`, `WEBLATE_SECURE_PROXY_SSL_HEADER=HTTP_X_FORWARDED_PROTO,https`, and `WEBLATE_CSRF_TRUSTED_ORIGINS=https://venedikgames.com`. Mark the variable **masked** where possible; use **protected** on protected branches.

```bash
cd /opt/coe/venedik-main   # or the repo root locally
# locally: create .env.weblate yourself
docker compose -f docker-compose.weblate.yml up -d
```

Public URL: `https://venedikgames.com/localize` (basic-auth: `roc` / `RocLoc2026`). Daily backups at 02:17 run inside the `backup` service; files land in `weblate-backups/`.

Teardown:

```bash
docker compose -f docker-compose.weblate.yml down -v
```