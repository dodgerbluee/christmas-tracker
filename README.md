# Christmas Gift List

Angular and Go gift tracker with private lists, optional prices, recipient history, and sharing. A list belongs to one group and year. An owner can grant a user **Viewer** or **Editor** access by entering their app username. Comparisons include gifts from lists the signed-in user can open.

## Run locally

Requires Node.js 22, Go 1.26 or later, and a C compiler for SQLite (Xcode Command Line Tools on macOS).

```sh
npm --prefix web ci
npm --prefix web run build
go build -o christmas .
./christmas user alice
```

Type a password of at least 12 bytes into standard input and end input with Ctrl+D. Use the same command for additional local users or to reset a password. To enter it without terminal echo in zsh:

```zsh
read -rs 'gift_password?Password: '
printf '\n'
printf '%s' "$gift_password" | ./christmas user alice
unset gift_password
```

Run `./christmas` and open <http://127.0.0.1:8080>. The Angular build and API share the same origin. SQLite data defaults to `christmas.db`. Set `DATABASE_PATH` to use a different file.

## authentik sign-in

Create an OAuth2/OpenID provider in authentik with a **confidential** client, the provider-specific issuer, and permission for the accounts that should be able to sign in. Enable authorization-code flow and the `openid` and `profile` scopes. Register the exact redirect URI `https://gifts.example.com/api/auth/oidc/callback`, substituting the app's URL.

Set these environment variables for the Go service:

| Variable | Value |
| --- | --- |
| `AUTH_MODE` | `password` (default), `oidc`, or `both` |
| `PUBLIC_ORIGIN` | App URL, e.g. `https://gifts.example.com`. Defaults to `http://127.0.0.1:8080`. |
| `OIDC_ISSUER` | Issuer from authentik, typically `https://auth.example.com/application/o/gifts/` |
| `OIDC_CLIENT_ID` | authentik client ID |
| `OIDC_CLIENT_SECRET` | authentik client secret |
| `ADDR` | Listen address for Go, default `127.0.0.1:8080` |
| `WEB_DIR` | Optional Angular build directory override |

Put an HTTPS reverse proxy in front of Go for a remote deployment. Users who sign in through authentik get an app username on first sign-in. They can find it in the header and give it to a list owner. In `both` mode, local users can sign in with their password and select **Link authentik** to use either login method for that account. Existing accounts stay separate if their usernames collide. Signing out ends the app session.

## Import the spreadsheets

Run a dry run first. It reports source cells whose prices or assignments need review.

```sh
./christmas import -year 2024 '[OFFICIAL]Kids Christmas List 2024.xlsx'
./christmas import -year 2025 'Christmas 25.xlsx'
./christmas import -year 2026 'Christmas 26.xlsx'
```

After reviewing the report, repeat each desired command with `-owner alice -commit` before the workbook path. Use the actual app username for the owner. Import inserts gifts into **Kids** and **Extended Family** as applicable. New lists start private. Rerunning the same import leaves existing source rows untouched. The importer preserves gift numbers and leaves ambiguous prices and purchase status unspecified. It reports subtotal, placeholder, and supplemental note cells that need manual review.

The 2026 workbook’s Sanders tab repeats the 2025 gift entries. If that tab is a carryover, use `-sheet Kids` for the 2026 import.

## Container image

GitHub Actions publishes `linux/amd64` images to `ghcr.io/dodgerbluee/christmas-tracker`. Pushing a version tag such as `v0.1.0` publishes `0.1.0`. Running **Build and Push Docker Image** manually on a branch publishes a `sha-<commit>` tag.

```sh
docker volume create christmas-data
docker run --rm -i -v christmas-data:/data ghcr.io/dodgerbluee/christmas-tracker:0.1.0 user alice
docker run --rm -p 127.0.0.1:8080:8080 -v christmas-data:/data ghcr.io/dodgerbluee/christmas-tracker:0.1.0
```

For authentik, pass the environment variables listed above to the container. To import an Excel file, mount it read-only into a one-off container alongside the same data volume and pass the container path to the `import` command.
