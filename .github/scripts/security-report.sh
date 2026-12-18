#!/usr/bin/env bash
# Renders the Security workflow's findings as markdown, for the job summary
# and the nightly issue.
#
#   security-report.sh <scans-dir> [<needs-json>] [<run-url>]
#
# <scans-dir> holds one folder per scan job, named after its artifact:
#   scan-go/govulncheck.json         govulncheck -format json
#   scan-npm/npm-audit.json          npm audit --json
#   scan-images-<image>/trivy.json   the image as this branch builds it
#   scan-released-<image>/trivy.json the image as last released (:latest)
# <needs-json> is the report job's `needs`: a job that failed without
# leaving findings is listed as one that could not run.
#
# The last line is an HTML comment with the vulnerability IDs, so the next
# night can tell what is new and what was fixed.
set -euo pipefail

dir="$1"
needs="${2:-}"
[ -n "$needs" ] || needs='{}'
run_url="${3:-}"

# One row per vulnerability, package and place:
# {sev, id, url, title, pkg, installed, fixed, where}
rows() {
  local f name
  for f in "$dir"/scan-images-*/trivy.json "$dir"/scan-released-*/trivy.json; do
    [ -f "$f" ] || continue
    name="$(basename "$(dirname "$f")")"
    case "$name" in
      scan-images-*) where="${name#scan-images-} (main)" ;;
      *) where="${name#scan-released-}:latest" ;;
    esac
    jq -c --arg where "$where" '
      .Results[]? | .Vulnerabilities[]? | {
        sev: .Severity, id: .VulnerabilityID, url: (.PrimaryURL // ""),
        title: (.Title // ""), pkg: .PkgName,
        installed: .InstalledVersion, fixed: (.FixedVersion // ""),
        where: $where
      }' "$f"
  done

  # Only what the code calls: what govulncheck fails on, in text mode
  f="$dir/scan-go/govulncheck.json"
  if [ -f "$f" ]; then
    jq -c -s '
      (map(select(.osv) | .osv | {key: .id, value: .}) | from_entries) as $osv
      | map(select(.finding.trace[0].function?) | .finding) | unique_by(.osv)[]
      | $osv[.osv] as $o | {
          sev: "GO", id: .osv,
          url: ($o.database_specific.url // "https://pkg.go.dev/vuln/\(.osv)"),
          title: ($o.summary // ""), pkg: .trace[0].module,
          installed: (.trace[0].version // ""), fixed: (.fixed_version // ""),
          where: "Go modules"
        }' "$f"
  fi

  # The advisories behind each high or critical package; a `via` that is a
  # string names another package, whose own advisories are listed for it
  f="$dir/scan-npm/npm-audit.json"
  if [ -f "$f" ]; then
    jq -c '
      .vulnerabilities // {} | to_entries[] | .value
      | select(.severity == "high" or .severity == "critical")
      | . as $p | .via[] | objects | {
          sev: (.severity | ascii_upcase),
          id: (.url | split("/") | last), url: .url,
          title: (.title // ""), pkg: .name, installed: (.range // ""),
          fixed: (if $p.fixAvailable then "available" else "" end),
          where: "web (npm)"
        }' "$f"
  fi
}

all="$(rows | jq -s '.')"

# Grouped by vulnerability, most severe first
table="$(jq -r '
  def rank: {"CRITICAL": 0, "HIGH": 1, "GO": 2}[.] // 3;
  def cell: gsub("\\|"; "\\|") | gsub("\n"; " ");
  def short: if length > 90 then .[0:87] + "…" else . end;
  group_by(.id)
  | map({
      sev: .[0].sev, id: .[0].id, url: .[0].url, title: .[0].title,
      pkgs: (map(.pkg) | unique | join(", ")),
      versions: (map(if .fixed == "" then .installed
                     else "\(.installed) → \(.fixed)" end) | unique | join(", ")),
      where: (map(.where) | unique | join(", "))
    })
  | sort_by((.sev | rank), .id)[]
  | "| \(if .sev == "GO" then "reachable" else .sev end) "
    + "| [\(.id)](\(.url)) | \(.title | short | cell) "
    + "| \(.pkgs | cell) | \(.versions | cell) | \(.where) |"
' <<<"$all")"

# Failed, or cancelled, without a single finding to show for it
broken="$(jq -r --argjson rows "$all" '
  to_entries[]
  | select(.value.result == "failure" or .value.result == "cancelled")
  | .key as $job
  | select(
      ($job == "go" and ($rows | map(select(.where == "Go modules")) | length) == 0)
      or ($job == "npm" and ($rows | map(select(.where == "web (npm)")) | length) == 0)
      or ($job == "images" and ($rows | map(select(.where | endswith("(main)"))) | length) == 0)
      or ($job == "released" and ($rows | map(select(.where | endswith(":latest"))) | length) == 0)
    )
  | "- `\($job)`: \(.value.result), and left no findings: see the run"
' <<<"$needs")"

if [ -n "$table" ]; then
  echo "## Known vulnerabilities"
  echo
  echo "| Severity | ID | Summary | Package | Installed → Fixed | Where |"
  echo "|---|---|---|---|---|---|"
  echo "$table"
  echo
  # Where says what it takes: only on :latest, a release; on main, a change
  echo "_(main)_ is the image as main builds it, which needs a change to fix;"
  echo "_:latest_ only is fixed by a release."
  echo "_reachable_ is a Go vulnerability in code Docktrine calls."
else
  echo "## No known vulnerabilities"
fi
if [ -n "$broken" ]; then
  echo
  echo "## Jobs that could not run"
  echo
  echo "$broken"
fi
if [ -n "$run_url" ]; then
  echo
  echo "$run_url"
fi
echo
echo "<!-- ids: $(jq -r 'map(.id) | unique | join(" ")' <<<"$all") -->"
