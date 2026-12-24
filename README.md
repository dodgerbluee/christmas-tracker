# Christmas Gift List

Angular and Go gift tracker with private lists, optional prices, recipient history, and sharing. A list belongs to one group and year. An owner can grant a user **Viewer** or **Editor** access by entering their app username. Comparisons include gifts from lists the signed-in user can open.

## Run locally

Requires Node.js 22 and Go 1.26 or later.

```sh
npm --prefix web ci
npm --prefix web run build
go build -o christmas .
./christmas
```

Open <http://127.0.0.1:8080> and create the first account. This account is the administrator. Complete this step before granting others access to the site. The administrator can create additional password users in **Admin settings**. For administrator password recovery, run `./christmas user YOUR_USERNAME` and supply a new password of at least 10 characters on standard input. It also restores password sign-in for the administrator if it was disabled.

SQLite data defaults to `christmas.db`. Set `DATA_DIR` to use a different directory or `DATABASE_PATH` to override the full file path. Set `ADDR` to change the listening address, or `WEB_DIR` to override the Angular build directory.

## Configure authentik or another OIDC provider

1. Set `PUBLIC_ORIGIN` to the HTTPS URL of the app, such as `https://xmas.dbluee.net`, and place an HTTPS reverse proxy in front of Go.
2. Sign in as administrator and open **Admin settings**. Copy the displayed redirect URI into a confidential OAuth2/OpenID provider in authentik. Enable authorization-code flow and the `openid` and `profile` scopes.
3. Enter the provider's issuer URL, client ID, and client secret in **Admin settings**. Test the discovery connection, enable OIDC, and save. A blank secret retains the saved credential when the issuer and client ID are unchanged.
4. To run with OIDC only, keep password login on until you use **Link authentik** to link the administrator's existing account. Verify it works, then turn off password login in **Admin settings**.

Enable automatic account creation if authentik users permitted by your provider should receive their own app accounts. Otherwise, users can link an existing password account while both methods are enabled. App usernames are shown in the header for sharing. The admin role only grants access to instance settings and account creation. Gift lists still use their owner and sharing permissions.

Existing databases keep their first-created account as administrator. Deployments that previously set OAuth environment variables have them imported into SQLite on the first upgrade. Remove `AUTH_MODE` and the `OIDC_*` variables after upgrading and manage sign-in from **Admin settings**. Keep `PUBLIC_ORIGIN` set to the public URL.

## Import the spreadsheets

Run a dry run first. It reports source cells whose prices or assignments need review.

```sh
./christmas import -year 2024 '[OFFICIAL]Kids Christmas List 2024.xlsx'
./christmas import -year 2025 'Christmas 25.xlsx'
./christmas import -year 2026 'Christmas 26.xlsx'
```

After reviewing the report, repeat each desired command with `-owner alice -commit` before the workbook path. Use the actual app username for the owner. Import inserts gifts into **Kids** and **Extended Family** as applicable. New lists start private. Rerunning the same import leaves existing source rows untouched. The importer preserves gift numbers and leaves ambiguous prices and purchase status unspecified. It reports subtotal, placeholder, and supplemental note cells that need manual review.

The 2026 workbook’s Sanders tab repeats the 2025 gift entries. If that tab is a carryover, use `-sheet Kids` for the 2026 import.

## Deploy with Portainer

GitHub Actions publishes `linux/amd64` images to `ghcr.io/dodgerbluee/christmas-tracker`. Pushes to `main` or `master` publish `dev` and `sha-<commit>` tags. Run **Promote Dev to Production** in GitHub Actions with a version and the confirmation `promote` to publish the tested `dev` digest as the version, `prod`, and `latest`, and create a GitHub release. Optionally supply the tested digest to prevent promoting a newer build.

Set the stack's `PUBLIC_ORIGIN` to your HTTPS app URL and point your reverse proxy at the Docker host on port 8080.

```yaml
services:
  christmas-tracker:
    image: ghcr.io/dodgerbluee/christmas-tracker:latest
    restart: unless-stopped
    ports:
      - "8080:8080"
    environment:
      PUBLIC_ORIGIN: "${PUBLIC_ORIGIN:?Set PUBLIC_ORIGIN to your HTTPS URL}"
    volumes:
      - christmas-data:/data

volumes:
  christmas-data:
```

Both named volumes and local Docker host bind mounts are supported at `/data`. The container uses `/data/christmas.db` by default and creates the database directory as needed. Like Docked, it uses the default container user and leaves mount ownership alone. For a bind mount, replace `christmas-data:/data` with `/docker/christmas-tracker:/data` and remove the top-level named volume declaration.

Keep the same volume when upgrading to retain users, gift lists, and sign-in settings. To import Excel, mount the file read-only into a one-off container alongside the same data volume and pass the container path to the `import` command.

## Sales tax

Enter a percentage in **Settings → Sales Tax**. In a gift dialog, **Add tax** rounds the estimated tax to the nearest cent and updates the price before saving.

Use **Add Recipient** for a gift that goes to more than one person. **Split** divides the price across the selected recipients to the cent. **Duplicate** gives each recipient the full price. Use the group field to move a gift to another group in the same year. **Stocking** items have their own badge. Their prices contribute to total value, but they do not count as gifts or advance gift numbering. **Wish List** entries stay visible and are excluded from the gift count.

## Organizing gifts

Drag the six-dot grip next to a recipient’s name onto another card to change the order. You can also use **List options → Recipient order**. Everyone sharing that group and year sees the same order.

Drag a gift by its grip. Drop near an edge to reorder, or in the middle of another gift for that recipient to combine them. You can also select two items and choose **Combine into one gift**. Review the recipient and all items, then choose **Confirm merge**. Cancel leaves the order and selection unchanged. Combined gifts appear in one row with a shared price total. Tap the names to view or edit each item’s price, notes, giver and status, or choose **Separate gifts**. Choose **Edit all items** to update status, giver, category (including Stocking), or notes together. Fields set to **No change** retain each item’s original value. Use **Select** to set **Status** or **From** across rows and recipients. Both changes apply to every item in each selected row. Moving a single item to another recipient or group takes it out of the combined gift.

The summary tracks **Purchased**, **Received**, and **Wrapped** as cumulative percentages of **Total gifts**. Mark a gift Received when it arrives. A wrapped gift counts toward all three percentages. Wish List and Stocking items are excluded. A combined gift counts once and reaches each stage when all its included items do.

Purchased, received, and wrapped gifts share a sequence with imported gifts that have a positive numeric label and unspecified status. Each recipient starts at 1. A combined gift takes one number when any item qualifies. Reordering updates the displayed numbers and preserves the original labels.

## Christmas Checklist

The **Christmas Checklist** tab opens your personal checklist for the selected year. It works even if you have no gift lists. Add a task as **Yearly** to have it appear unchecked each new year, or **One-time** to keep it in just the selected year. Use the year arrows to review earlier checkmarks or plan ahead. Removing a yearly task stops it from the selected year onward and preserves earlier years.


## Gift history

Open the group dropdown and choose **Gift history** to see the latest 100 gift changes for that group and year. Everyone with access to the list can see the recipient, gift names, action, username, and time. History begins when this version is installed. It includes merges, separations, reordering, additions, edits, bulk changes, moves between lists, and deletions. Gift names remain in history after deletion.
