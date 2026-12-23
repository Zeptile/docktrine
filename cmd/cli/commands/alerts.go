package commands

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/spf13/cobra"
)

var (
	alertsJSON     bool
	alertsResolved bool
	certsCheck     bool
	certAdd        struct{ name, cert, key string }
)

type alertView struct {
	ID         int64      `json:"id"`
	Kind       string     `json:"kind"`
	Subject    string     `json:"subject"`
	Severity   string     `json:"severity"`
	Message    string     `json:"message"`
	FirstSeen  time.Time  `json:"first_seen"`
	LastSeen   time.Time  `json:"last_seen"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	Event      bool       `json:"event,omitempty"`
}

var alertsCmd = &cobra.Command{
	Use:   "alerts",
	Short: "What's wrong right now: certificates, the load balancer, replicas, nodes",
	Long: `Open alerts, most severe first. An alert opens once, updates while it
lasts, and resolves by itself when the condition clears.

  docktrine alerts               # open ones
  docktrine alerts --resolved    # and the ones resolved lately, and events`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		path := "/alerts"
		if alertsResolved {
			path += "?resolved=true"
		}
		var alerts []alertView
		if err := apiJSON("GET", path, nil, &alerts); err != nil {
			return err
		}
		if alertsJSON {
			return printJSON(alerts)
		}
		if len(alerts) == 0 {
			fmt.Println("No alerts.")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "SEVERITY\tKIND\tSUBJECT\tSINCE\tMESSAGE")
		for _, a := range alerts {
			sev := a.Severity
			if a.Event {
				sev = "event"
			} else if a.ResolvedAt != nil {
				sev = "resolved"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", sev, a.Kind, a.Subject,
				a.FirstSeen.Local().Format("2006-01-02 15:04"), a.Message)
		}
		return w.Flush()
	},
}

type certificatesView struct {
	Uploaded             []lb.Certificate       `json:"uploaded"`
	DefaultCertificateID *int64                 `json:"default_certificate_id"`
	DNSWildcards         []string               `json:"dns_wildcards"`
	Served               []lb.ServedCertificate `json:"served"`
}

func init() {
	alertsCmd.Flags().BoolVar(&alertsJSON, "json", false, "Print the raw JSON")
	alertsCmd.Flags().BoolVar(&alertsResolved, "resolved", false, "Include recently resolved alerts and events")
	rootCmd.AddCommand(alertsCmd)

	certs := &cobra.Command{
		Use:   "certs",
		Short: "Certificates: what each hostname gets, and the uploaded ones",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, args []string) error { return listCerts() },
	}
	certs.Flags().BoolVar(&certsCheck, "check", false, "Check every hostname now instead of showing the last check")
	add := &cobra.Command{Use: "add", Short: "Upload a certificate and its key (PEM files)", Args: cobra.NoArgs, RunE: addCert}
	add.Flags().StringVar(&certAdd.name, "name", "", "Its name")
	add.Flags().StringVar(&certAdd.cert, "cert", "", "Certificate file, the chain after it")
	add.Flags().StringVar(&certAdd.key, "key", "", "Private key file")
	for _, f := range []string{"name", "cert", "key"} {
		_ = add.MarkFlagRequired(f)
	}
	rm := &cobra.Command{Use: "rm <id>", Short: "Delete an uploaded certificate", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := strconv.ParseInt(args[0], 10, 64); err != nil {
				return fmt.Errorf("give the certificate's id (docktrine routes certs)")
			}
			if err := apiJSON("DELETE", "/lb/certificates/"+args[0], nil, nil); err != nil {
				return err
			}
			fmt.Println("Deleted certificate " + args[0] + ".")
			return nil
		}}
	certs.AddCommand(add, rm)
	routesCmd.AddCommand(certs)
}

func listCerts() error {
	path := "/lb/certificates"
	if certsCheck {
		path += "?check=true"
	}
	var v certificatesView
	if err := apiJSON("GET", path, nil, &v); err != nil {
		return err
	}
	if routesJSON {
		return printJSON(v)
	}
	now := time.Now()
	if len(v.Served) == 0 {
		fmt.Println("No hostnames checked yet (the load balancer is off, or try --check).")
	} else {
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "HOSTNAME\tCERTIFICATE\tISSUER\tEXPIRES")
		for _, s := range v.Served {
			what, expires := "acme", s.NotAfter.Local().Format("2006-01-02")
			switch {
			case s.Missing:
				what, expires = "none yet", "-"
				if s.Error != "" {
					what += " (" + s.Error + ")"
				}
			case s.CertificateID != nil:
				what = "uploaded #" + strconv.FormatInt(*s.CertificateID, 10)
			}
			if s.Expiring(now) {
				expires += " (soon)"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Hostname, what, s.Issuer, expires)
		}
		w.Flush()
	}
	if len(v.Uploaded) > 0 {
		fmt.Println()
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tUPLOADED\tDOMAINS\tEXPIRES")
		for _, c := range v.Uploaded {
			name := c.Name
			if v.DefaultCertificateID != nil && *v.DefaultCertificateID == c.ID {
				name += " (default)"
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", c.ID, name, strings.Join(c.Domains, " "), c.ExpiresAt.Local().Format("2006-01-02"))
		}
		w.Flush()
	}
	if len(v.DNSWildcards) > 0 {
		fmt.Println("\nBy DNS-01: " + strings.Join(v.DNSWildcards, " "))
	}
	return nil
}

func addCert(cmd *cobra.Command, args []string) error {
	cert, err := os.ReadFile(certAdd.cert)
	if err != nil {
		return err
	}
	key, err := os.ReadFile(certAdd.key)
	if err != nil {
		return err
	}
	var c lb.Certificate
	if err := apiJSON("POST", "/lb/certificates", map[string]string{
		"name": certAdd.name, "cert_pem": string(cert), "key_pem": string(key),
	}, &c); err != nil {
		return err
	}
	fmt.Printf("Uploaded certificate %d for %s, expires %s.\n", c.ID, strings.Join(c.Domains, " "), c.ExpiresAt.Local().Format("2006-01-02"))
	fmt.Printf("Use it on a route with tls certificate:%d, or as the default certificate (default_certificate_id in PATCH /api/lb/settings).\n", c.ID)
	return nil
}
