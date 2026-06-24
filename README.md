# workspace-adoption-export

A tiny, single-file Go tool that exports **Google Workspace adoption numbers**
to a CSV: total users and 30-day active users per app (Gmail, Drive, Calendar,
Meet) plus 28-day engaged users for Chat.

Raw counts only — no percentages, no thresholds. You decide what to do with the
numbers (compute adoption %, feed a dashboard, whatever).

It reads the Admin SDK **Reports API** "customers usage" report using your own
Google Cloud service account. Bring your own key, authorize one read-only scope,
run it.

```
customer_id,report_date,total_users,logins_30d,gmail_active_30d,drive_active_30d,calendar_active_30d,meet_active_30d,chat_engaged_28d
my_customer,2026-06-17,31,23,11,23,12,9,7
```

## Why a separate tool?

Google settles each service's 30-day aggregate on a **different day** (Gmail /
Calendar / Meet lag a few days behind Drive). The newest available date is
almost always *partial* — the lagging services come back empty and look like
zero. This tool walks back to the newest **complete** report so every number is
real.

## Requirements

- [Go](https://go.dev/dl/) 1.21 or newer.
- A Google Cloud **service account** with **domain-wide delegation**.
- A Workspace **super admin** email to impersonate (the report runs "as" them).

## One-time setup

### 1. Create a service account + key

1. In the [Google Cloud Console](https://console.cloud.google.com/), pick or
   create a project.
2. Enable the **Admin SDK API** (APIs & Services → Library → "Admin SDK API").
3. IAM & Admin → **Service Accounts** → *Create service account*.
4. On the new account: **Keys** → *Add key* → *Create new key* → **JSON**.
   Save the file (e.g. `sa.json`). Keep it secret.
5. Note the service account's **Unique ID** (a long number) — you need it next.

### 2. Authorize the scope (domain-wide delegation)

In the [Google Workspace Admin console](https://admin.google.com/):

1. **Security → Access and data control → API controls → Domain-wide delegation**.
2. *Add new*.
3. **Client ID** = the service account's Unique ID from step 1.5.
4. **OAuth scopes** = `https://www.googleapis.com/auth/admin.reports.usage.readonly`
5. Authorize.

That single read-only scope is all this tool needs.

## Run

### Linux / macOS

```bash
# run directly
go run . -key sa.json -admin admin@yourdomain.com

# or build a binary
go build -o workspace-adoption-export .
./workspace-adoption-export -key sa.json -admin admin@yourdomain.com
```

### Windows (PowerShell)

```powershell
go build -o workspace-adoption-export.exe .
.\workspace-adoption-export.exe -key sa.json -admin admin@yourdomain.com
```

By default it writes `usage-<date>.csv` in the current directory.

## Options

| Flag | Default | Description |
|------|---------|-------------|
| `-key` | `$SA_KEY_FILE` | Path to the service-account JSON key file. **Required.** |
| `-admin` | `$ADMIN_EMAIL` | Super-admin email to impersonate. **Required.** |
| `-customer` | `my_customer` | Customer ID. `my_customer` = the admin's own tenant. |
| `-date` | newest available | Force a specific report date (`YYYY-MM-DD`). |
| `-walkback` | `10` | How many days to walk back looking for a complete report. |
| `-out` | `usage-<date>.csv` | Output file. Use `-` for stdout. |

### Resellers: one row per customer

`-customer` targets a single tenant. To export your whole customer base, get
the customer IDs (e.g. from the Reseller API or the Admin console) and loop,
appending to one file:

```bash
for cid in C00aaaa11 C00bbbb22 C00cccc33; do
  go run . -key sa.json -admin admin@yourdomain.com -customer "$cid" -out - | tail -n +2
done
```

(`tail -n +2` drops the repeated header; write the header once yourself.)

## Notes

- **`total_users`** is `accounts:num_users` — *every* account in the tenant,
  including Cloud Identity Free accounts that never use Workspace apps. It is
  **not** your licensed-seat count. If you resell seats, use your own license
  figure as the denominator; this column is the tenant-wide total.
- Chat has no "active users" metric and only a 28-day window, so we report
  `chat:num_28day_engaged_users`.
- Docs / Sheets / Slides have no separate customer-report namespace — they roll
  up into Drive.
- Reports lag ~2–6 days; a fresh date legitimately has no data yet.

## License

MIT — see [LICENSE](LICENSE).
