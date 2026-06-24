// Command workspace-adoption-export pulls Google Workspace adoption numbers
// (30-day active users per app) for a Workspace tenant and writes them to a CSV.
//
// It uses the Admin SDK Reports API "customers usage" report with a service
// account that has domain-wide delegation. Output is raw counts per column
// (total users, and 30-day active users for Gmail/Drive/Calendar/Meet, plus
// 28-day engaged users for Chat) — no percentages, so you can compute whatever
// ratios you like yourself.
//
// Usage:
//
//	workspace-adoption-export -key sa.json -admin admin@yourdomain.com
//
// See README.md for the one-time service-account / scope setup.
package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2/google"
)

// scope is the only OAuth scope this tool needs (read-only usage reports).
const scope = "https://www.googleapis.com/auth/admin.reports.usage.readonly"

// params are the Reports API parameters we request. Requesting them explicitly
// keeps the response small. Google has no "active users" metric for Chat and
// only a 28-day window there, so we use engaged users. Docs/Sheets/Slides have
// no separate customer-report namespace (they roll up into Drive).
var params = []string{
	"accounts:num_users",
	"accounts:num_30day_logins",
	"gmail:num_30day_active_users",
	"drive:num_30day_active_users",
	"calendar:num_30day_active_users",
	"meet:num_30day_active_users",
	"chat:num_28day_engaged_users",
}

// csvHeader is the output column order.
var csvHeader = []string{
	"customer_id",
	"report_date",
	"total_users",
	"logins_30d",
	"gmail_active_30d",
	"drive_active_30d",
	"calendar_active_30d",
	"meet_active_30d",
	"chat_engaged_28d",
}

func main() {
	keyFile := flag.String("key", envOr("SA_KEY_FILE", ""), "Path to the service-account JSON key file (or set SA_KEY_FILE)")
	admin := flag.String("admin", envOr("ADMIN_EMAIL", ""), "Admin user to impersonate, e.g. admin@yourdomain.com (or set ADMIN_EMAIL)")
	customer := flag.String("customer", "my_customer", `Customer ID; "my_customer" = the impersonated admin's own tenant`)
	date := flag.String("date", "", "Specific report date YYYY-MM-DD (default: newest available)")
	walkback := flag.Int("walkback", 10, "How many days to walk back looking for a complete report")
	out := flag.String("out", "", `Output CSV file (default: usage-<date>.csv; use "-" for stdout)`)
	flag.Parse()

	if *keyFile == "" || *admin == "" {
		fmt.Fprintln(os.Stderr, "error: -key and -admin are required")
		flag.Usage()
		os.Exit(2)
	}

	if err := run(*keyFile, *admin, *customer, *date, *walkback, *out); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(keyFile, admin, customer, date string, walkback int, out string) error {
	keyJSON, err := os.ReadFile(keyFile)
	if err != nil {
		return fmt.Errorf("read key file: %w", err)
	}

	// Domain-wide delegation: build a JWT config from the key and impersonate
	// the admin user.
	cfg, err := google.JWTConfigFromJSON(keyJSON, scope)
	if err != nil {
		return fmt.Errorf("parse key (is this a service-account JSON key?): %w", err)
	}
	cfg.Subject = admin
	client := cfg.Client(nil)

	// Determine the newest date to probe. The Reports API lags a few days, and
	// each service settles on a different day, so we walk back to the newest
	// fully-available ("complete") report.
	start := time.Now().AddDate(0, 0, -2)
	if date != "" {
		start, err = time.Parse("2006-01-02", date)
		if err != nil {
			return fmt.Errorf("invalid -date (want YYYY-MM-DD): %w", err)
		}
		walkback = 1 // honour the exact date the user asked for
	}

	row, usedDate, err := fetchComplete(client, customer, start, walkback)
	if err != nil {
		return err
	}

	record := []string{
		customer,
		usedDate,
		itoa(row["accounts:num_users"]),
		itoa(row["accounts:num_30day_logins"]),
		itoa(row["gmail:num_30day_active_users"]),
		itoa(row["drive:num_30day_active_users"]),
		itoa(row["calendar:num_30day_active_users"]),
		itoa(row["meet:num_30day_active_users"]),
		itoa(row["chat:num_28day_engaged_users"]),
	}

	w := os.Stdout
	if out != "-" {
		name := out
		if name == "" {
			name = fmt.Sprintf("usage-%s.csv", usedDate)
		}
		f, err := os.Create(name)
		if err != nil {
			return fmt.Errorf("create output: %w", err)
		}
		defer f.Close()
		w = f
		defer fmt.Fprintf(os.Stderr, "wrote %s (report date %s)\n", name, usedDate)
	}

	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return err
	}
	if err := cw.Write(record); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

// fetchComplete walks back from start up to walkback days and returns the
// parameter values for the newest date with a complete report (no
// PARTIAL_DATA_AVAILABLE / DATA_NOT_AVAILABLE warning).
func fetchComplete(client *http.Client, customer string, start time.Time, walkback int) (map[string]int, string, error) {
	var lastErr error
	for i := 0; i < walkback; i++ {
		d := start.AddDate(0, 0, -i).Format("2006-01-02")
		values, complete, err := fetchDate(client, customer, d)
		if err != nil {
			lastErr = err
			continue
		}
		if complete {
			return values, d, nil
		}
	}
	if lastErr != nil {
		return nil, "", fmt.Errorf("no complete report in the last %d days (last error: %w)", walkback, lastErr)
	}
	return nil, "", fmt.Errorf("no complete report in the last %d days", walkback)
}

type apiResponse struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Warnings []struct {
		Code string `json:"code"`
	} `json:"warnings"`
	UsageReports []struct {
		Parameters []struct {
			Name        string `json:"name"`
			IntValue    string `json:"intValue"`
			StringValue string `json:"stringValue"`
		} `json:"parameters"`
	} `json:"usageReports"`
}

// fetchDate requests one date. complete=false means the report is missing or
// flagged partial (a lagging service hasn't landed yet).
func fetchDate(client *http.Client, customer, date string) (values map[string]int, complete bool, err error) {
	q := url.Values{}
	q.Set("customerId", customer)
	q.Set("parameters", strings.Join(params, ","))
	endpoint := fmt.Sprintf("https://admin.googleapis.com/admin/reports/v1/usage/dates/%s?%s", date, q.Encode())

	resp, err := client.Get(endpoint)
	if err != nil {
		return nil, false, fmt.Errorf("request %s: %w", date, err)
	}
	defer resp.Body.Close()

	var r apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, false, fmt.Errorf("decode %s: %w", date, err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := resp.Status
		if r.Error != nil && r.Error.Message != "" {
			msg = r.Error.Message
		}
		return nil, false, fmt.Errorf("HTTP %d for %s: %s", resp.StatusCode, date, msg)
	}

	for _, w := range r.Warnings {
		if w.Code == "PARTIAL_DATA_AVAILABLE" || w.Code == "DATA_NOT_AVAILABLE" {
			return nil, false, nil
		}
	}
	if len(r.UsageReports) == 0 {
		return nil, false, nil
	}

	values = make(map[string]int)
	for _, rep := range r.UsageReports {
		for _, p := range rep.Parameters {
			v := p.IntValue
			if v == "" {
				v = p.StringValue
			}
			n, _ := strconv.Atoi(v)
			values[p.Name] = n
		}
	}
	return values, true, nil
}

func itoa(n int) string { return strconv.Itoa(n) }

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
