package commands

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/spf13/cobra"
)

func routesStatus(_ *cobra.Command, args []string) error {
	var st struct {
		Error  string              `json:"error,omitempty"`
		Routes []deploy.RouteState `json:"routes"`
	}
	if err := apiJSON("GET", "/routes/state", nil, &st); err != nil {
		return err
	}
	if len(args) == 1 {
		r, err := findRoute(args[0])
		if err != nil {
			return err
		}
		only := []deploy.RouteState{}
		for _, s := range st.Routes {
			if s.ID == r.ID {
				only = append(only, s)
			}
		}
		if len(only) == 0 {
			return fmt.Errorf("route %q is off", r.Name)
		}
		st.Routes = only
	}
	if routesJSON {
		return printJSON(st)
	}
	if st.Error != "" {
		fmt.Fprintln(os.Stderr, "Not measured: "+st.Error)
	}
	if len(st.Routes) == 0 {
		fmt.Println("No enabled routes.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tROUTE\tTRAFFIC (5 MIN)\tP95\tBACKEND\tNODE\tSTATE\tIN FLIGHT\tTAKES TRAFFIC")
	for _, r := range st.Routes {
		lead := fmt.Sprintf("%d\t%s\t%s\t%s", r.ID, r.Name, trafficText(r.Traffic), latencyText(r.Traffic.P95))
		if len(r.Backends) == 0 {
			fmt.Fprintf(w, "%s\t-\t-\t-\t-\t-\n", lead)
		}
		for _, b := range r.Backends {
			address, node, inFlight, takes := b.Address, b.Node, "?", "?"
			if address == "" {
				address = "-"
			}
			if node == "" {
				node = "-"
			}
			if b.InFlight != nil {
				inFlight = fmt.Sprint(*b.InFlight)
			}
			if b.TakesTraffic != nil {
				takes = map[bool]string{true: "yes", false: "no"}[*b.TakesTraffic]
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", lead, address, node, backendText(b), inFlight, takes)
			lead = "\t\t\t"
		}
	}
	return w.Flush()
}

func backendText(b deploy.BackendState) string {
	s := strings.ReplaceAll(b.State, "_", " ")
	if b.Replica != nil && b.Address == "" {
		s = "replica " + b.Replica.State
	}
	if b.Replica != nil && b.Replica.Lost {
		s += " (node lost)"
	}
	return s
}

func trafficText(t deploy.RouteTraffic) string {
	switch {
	case !t.Measured:
		return "not measured"
	case t.Connections != nil:
		return countText(*t.Connections, "connection")
	}
	s := countText(*t.Requests, "request")
	if *t.Err4xx > 0 {
		s += fmt.Sprintf(", %d 4xx", *t.Err4xx)
	}
	if *t.Err5xx > 0 {
		s += fmt.Sprintf(", %d 5xx", *t.Err5xx)
	}
	return s
}

func countText(n uint64, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

func latencyText(ms *float64) string {
	if ms == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f ms", *ms)
}
