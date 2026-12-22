package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/spf13/cobra"
)

var deviceFlags struct {
	out   string
	force bool
	all   bool
	yes   bool
	noDNS bool
}

var devicesCmd = &cobra.Command{
	Use:   "devices",
	Short: "Your own devices on the network, with the standard WireGuard apps",
	Long: `A device is one of your machines (a laptop, a phone) on the private network,
with the standard WireGuard apps. "add" makes its key pair here and writes
its config; Docktrine only gets the public key, so the config can't be shown
again. A device's key expires (90 days by default, a network setting):
renew it before then and the same config keeps working. Removing a user
removes their devices.

  docktrine network devices add laptop          # writes ./laptop.conf
  docktrine network devices add phone --out -   # prints it (e.g. | qrencode -t ansiutf8)
  docktrine network devices                     # yours
  docktrine network devices list --all          # everyone's (network.manage)
  docktrine network devices renew laptop
  docktrine network devices remove laptop

Import the file into the WireGuard app, or run "sudo wg-quick up ./laptop.conf".
Only the network's range goes through the tunnel, and the device's DNS
lookups: the gateway answers <environment>.<app>.internal for the services
the device may open and passes other names on (--no-dns leaves that out). A device opens the private
services of the environments its owner has the Connect permission
(apps.connect) on, as that access changes; a suspended user's devices are
cut off until they're reinstated.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return listDevices() },
}

func init() {
	add := &cobra.Command{Use: "add <name>", Short: "Add a device: makes its key here and writes its WireGuard config", Args: cobra.ExactArgs(1),
		RunE: addDevice}
	add.Flags().StringVarP(&deviceFlags.out, "out", "o", "", `Where to write the config (default ./<name>.conf; "-" prints it)`)
	add.Flags().BoolVar(&deviceFlags.force, "force", false, "Overwrite the file if it exists")
	add.Flags().BoolVar(&deviceFlags.noDNS, "no-dns", false, "Leave the network's DNS out of the config: reach services by address")

	list := &cobra.Command{Use: "list", Short: "List your devices", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return listDevices() }}
	list.Flags().BoolVar(&deviceFlags.all, "all", false, "Everyone's devices (network.manage)")

	renew := &cobra.Command{Use: "renew <name|id>", Short: "Make a device's key last another expiry period; an expired one comes back",
		Args: cobra.ExactArgs(1), RunE: renewDevice}

	remove := &cobra.Command{Use: "remove <name|id>", Short: "Remove a device: its config stops working for good",
		Args: cobra.ExactArgs(1), RunE: removeDevice}
	remove.Flags().BoolVarP(&deviceFlags.yes, "yes", "y", false, "Don't ask")

	expiry := &cobra.Command{Use: "expiry [days|off]", Short: "Show or set how long devices' keys last (network.manage to set)",
		Long: `A device's key lasts this long from when it's added or renewed; 90 days by
default. A new length applies from each device's next renewal; "off" also
stops the devices that haven't expired yet from expiring.`,
		Args: cobra.MaximumNArgs(1), RunE: deviceExpiry}

	devicesCmd.AddCommand(add, list, renew, remove, expiry)
	networkCmd.AddCommand(devicesCmd)
}

type device struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	Owner           string     `json:"owner"`
	Address         string     `json:"address"`
	Status          string     `json:"status"`
	LastHandshakeAt *time.Time `json:"last_handshake_at"`
	ExpiresAt       *time.Time `json:"expires_at"`
	ExpiresSoon     bool       `json:"expires_soon"`
}

func addDevice(cmd *cobra.Command, args []string) error {
	name := args[0]
	if err := wgnet.CheckDeviceName(name); err != nil {
		return err
	}
	out := deviceFlags.out
	if out == "" {
		out = name + ".conf"
	}
	if out != "-" && !deviceFlags.force {
		if _, err := os.Stat(out); err == nil {
			return fmt.Errorf("%s exists: give --out, or --force to overwrite it", out)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	private, public, err := wgnet.GenerateKey()
	if err != nil {
		return err
	}
	var res struct {
		Device device             `json:"device"`
		Config wgnet.DeviceConfig `json:"config"`
	}
	if err := apiJSON("POST", "/network/devices", map[string]string{"name": name, "public_key": public}, &res); err != nil {
		return err
	}
	if deviceFlags.noDNS {
		res.Config.DNS = nil
	}
	file := res.Config.File(private)
	if out == "-" {
		fmt.Print(file)
		fmt.Fprintf(os.Stderr, "\n%s is on the network at %s%s. This is the only copy of its private key.\n",
			name, res.Device.Address, expiresText(res.Device.ExpiresAt))
		return nil
	}
	if err := os.WriteFile(out, []byte(file), 0o600); err != nil {
		return fmt.Errorf("the device was added, but writing %s failed (%w): remove it with \"docktrine network devices remove %s\" and add it again", out, err, name)
	}
	// WriteFile keeps an existing file's mode
	if err := os.Chmod(out, 0o600); err != nil {
		return err
	}
	fmt.Printf("%s is on the network at %s%s.\n", name, res.Device.Address, expiresText(res.Device.ExpiresAt))
	fmt.Printf("Wrote %s: the only copy of its private key. Import it into the WireGuard app,\n", out)
	path := out
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, ".") {
		path = "./" + path
	}
	fmt.Printf("or run \"sudo wg-quick up %s\". It opens the private services of the environments\n", path)
	fmt.Println("you have the Connect permission (apps.connect) on.")
	return nil
}

func expiresText(t *time.Time) string {
	if t == nil {
		return ", with no expiry"
	}
	return ", until " + t.Local().Format("2006-01-02")
}

func listDevices() error {
	path := "/network/devices"
	if deviceFlags.all {
		path += "?all=true"
	}
	var devices []device
	if err := apiJSON("GET", path, nil, &devices); err != nil {
		return err
	}
	if networkJSON {
		return printJSON(devices)
	}
	if len(devices) == 0 {
		fmt.Println("No devices. Add one with \"docktrine network devices add <name>\".")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	header := "ID\tNAME\tADDRESS\tSTATUS\tLAST HANDSHAKE\tEXPIRES"
	if deviceFlags.all {
		header = "ID\tOWNER\tNAME\tADDRESS\tSTATUS\tLAST HANDSHAKE\tEXPIRES"
	}
	fmt.Fprintln(w, header)
	soon := []device{}
	for _, d := range devices {
		handshake := "never"
		if d.LastHandshakeAt != nil {
			handshake = time.Since(*d.LastHandshakeAt).Round(time.Second).String() + " ago"
		}
		expires := "never"
		if d.ExpiresAt != nil {
			expires = d.ExpiresAt.Local().Format("2006-01-02")
		}
		if d.ExpiresSoon {
			expires += " (renew)"
			soon = append(soon, d)
		}
		owner := ""
		if deviceFlags.all {
			owner = d.Owner + "\t"
		}
		fmt.Fprintf(w, "%d\t%s%s\t%s\t%s\t%s\t%s\n", d.ID, owner, d.Name, d.Address, d.Status, handshake, expires)
	}
	w.Flush()
	for _, d := range soon {
		if d.Status == wgnet.StatusExpired {
			fmt.Printf("\n%s has expired: \"docktrine network devices renew %s\" brings the same config back.", d.Name, d.Name)
		} else {
			fmt.Printf("\n%s expires on %s: \"docktrine network devices renew %s\" keeps it.", d.Name, d.ExpiresAt.Local().Format("2006-01-02"), d.Name)
		}
	}
	if len(soon) > 0 {
		fmt.Println()
	}
	return nil
}

// findDevice finds one of your devices by name, or anyone's by id.
func findDevice(ref string) (*device, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		return &device{ID: id, Name: ref}, nil
	}
	var devices []device
	if err := apiJSON("GET", "/network/devices", nil, &devices); err != nil {
		return nil, err
	}
	for _, d := range devices {
		if d.Name == ref {
			return &d, nil
		}
	}
	return nil, fmt.Errorf("you have no device named %q (someone else's: give its id, from \"docktrine network devices list --all\")", ref)
}

func renewDevice(cmd *cobra.Command, args []string) error {
	d, err := findDevice(args[0])
	if err != nil {
		return err
	}
	var renewed device
	if err := apiJSON("POST", "/network/devices/"+url.PathEscape(strconv.FormatInt(d.ID, 10))+"/renew", nil, &renewed); err != nil {
		return err
	}
	if renewed.ExpiresAt == nil {
		fmt.Printf("%s renewed: devices don't expire on this network.\n", renewed.Name)
	} else {
		fmt.Printf("%s renewed until %s; its config works as before.\n", renewed.Name, renewed.ExpiresAt.Local().Format("2006-01-02"))
	}
	return nil
}

func removeDevice(cmd *cobra.Command, args []string) error {
	d, err := findDevice(args[0])
	if err != nil {
		return err
	}
	if !deviceFlags.yes && !confirm(fmt.Sprintf("Remove the device %s? Its config stops working for good.", d.Name)) {
		return fmt.Errorf("cancelled")
	}
	if err := apiJSON("DELETE", "/network/devices/"+strconv.FormatInt(d.ID, 10), nil, nil); err != nil {
		return err
	}
	fmt.Printf("%s removed: the gateway drops it within seconds.\n", d.Name)
	return nil
}

func deviceExpiry(cmd *cobra.Command, args []string) error {
	var n struct {
		Network *struct {
			DeviceExpiryDays int `json:"device_expiry_days"`
		} `json:"network"`
		DeviceExpiryDays *int `json:"device_expiry_days"`
	}
	if len(args) == 0 {
		if err := apiJSON("GET", "/network", nil, &n); err != nil {
			return err
		}
		if n.Network == nil {
			return fmt.Errorf("the network is off")
		}
		printExpiry(n.Network.DeviceExpiryDays)
		return nil
	}
	days := 0
	if args[0] != "off" {
		d, err := strconv.Atoi(args[0])
		if err != nil || d < 1 {
			return fmt.Errorf("give a number of days, or off")
		}
		days = d
	}
	if err := apiJSON("PATCH", "/network", map[string]int{"device_expiry_days": days}, &n); err != nil {
		return err
	}
	printExpiry(*n.DeviceExpiryDays)
	return nil
}

func printExpiry(days int) {
	if days == 0 {
		fmt.Println("Devices' keys don't expire.")
		return
	}
	fmt.Printf("Devices' keys last %d days from when they're added or renewed.\n", days)
}
