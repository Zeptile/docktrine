package manifest

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Security profiles: how much a container is limited. Design:
// docs/plans/container-security.md, "Profiles".
const (
	// Docker's own settings, as before profiles
	ProfileDocker = "docker"
	// No new privileges, Docker's capabilities without NET_RAW, a limit on
	// processes
	ProfileDefault = "default"
	// No capabilities either, a read-only filesystem, and a user that isn't
	// root unless the spec says so
	ProfileStrict = "strict"
)

// Security is an environment's security profile and its adjustments. In
// docktrine.yaml and in JSON, a name alone is the profile without any.
type Security struct {
	// docker, default or strict; default when empty
	Profile string `yaml:"profile,omitempty" json:"profile"`
	// The user it runs as, a name or number, with an optional :group; the
	// image's when empty
	User string `yaml:"user,omitempty" json:"user,omitempty"`
	// Directories that stay writable under strict, a tmpfs each
	Writable []string `yaml:"writable,omitempty" json:"writable,omitempty"`
	// Processes and threads it may have; the profile's number when 0
	Pids int64 `yaml:"pids,omitempty" json:"pids,omitempty"`
	// Capabilities it gets back, among those Docker gives by default
	CapAdd []string `yaml:"cap_add,omitempty" json:"cap_add,omitempty"`
}

var securityKeys = []string{"profile", "user", "writable", "pids", "cap_add"}

func (s *Security) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = Security{}
		return n.Decode(&s.Profile)
	}
	// Decoding a node on its own doesn't refuse unknown keys
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if key := n.Content[i].Value; !slices.Contains(securityKeys, key) {
				return fmt.Errorf("line %d: security has no %q; it takes %s", n.Content[i].Line, key, strings.Join(securityKeys, ", "))
			}
		}
	}
	type plain Security
	return n.Decode((*plain)(s))
}

func (s *Security) UnmarshalJSON(data []byte) error {
	if strings.HasPrefix(strings.TrimSpace(string(data)), `"`) {
		*s = Security{}
		return json.Unmarshal(data, &s.Profile)
	}
	type plain Security
	return json.Unmarshal(data, (*plain)(s))
}

// dockerCapabilities are the ones Docker gives a container by default.
// Giving one back isn't host access; any other is.
var dockerCapabilities = []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD",
	"NET_BIND_SERVICE", "NET_RAW", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}

// CapabilityName is a capability as Docker lists it: CHOWN for cap_chown.
func CapabilityName(name string) string {
	return strings.TrimPrefix(strings.ToUpper(name), "CAP_")
}

// IsDockerCapability says whether Docker gives containers name by default.
func IsDockerCapability(name string) bool {
	return slices.Contains(dockerCapabilities, CapabilityName(name))
}

var userPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(:[A-Za-z0-9_][A-Za-z0-9_.-]*)?$`)

const maxPids = 4194304

// IsRootUser says whether a container's user, as an image or a spec names
// it, is root. An empty one is.
func IsRootUser(user string) bool {
	name, _, _ := strings.Cut(user, ":")
	if name == "" || name == "root" {
		return true
	}
	// As Docker reads it: 00 is root too
	uid, err := strconv.Atoi(name)
	return err == nil && uid == 0
}

func (s *Security) Validate() error {
	switch s.Profile {
	case "", ProfileDocker, ProfileDefault, ProfileStrict:
	default:
		return fmt.Errorf("security: the profile must be docker, default or strict, not %q", s.Profile)
	}
	if s.User != "" && !userPattern.MatchString(s.User) {
		return fmt.Errorf("security.user: %q must be a user's name or number", s.User)
	}
	if s.Pids < 0 || s.Pids > maxPids {
		return fmt.Errorf("security.pids must be between 1 and %d, or left out for the profile's own", maxPids)
	}
	if len(s.Writable) > 0 && s.Profile != ProfileStrict {
		return fmt.Errorf("security.writable is for the strict profile; under the others the whole filesystem is writable")
	}
	seen := map[string]bool{}
	for _, dir := range s.Writable {
		if !path.IsAbs(dir) || path.Clean(dir) != dir || dir == "/" || strings.ContainsAny(dir, ":,\n") {
			return fmt.Errorf("security.writable: %q must be the full path of a directory in the container, without a / at the end", dir)
		}
		for _, system := range []string{"/proc", "/sys", "/dev"} {
			if dir == system || strings.HasPrefix(dir, system+"/") {
				return fmt.Errorf("security.writable: %s can't be changed", dir)
			}
		}
		if seen[dir] {
			return fmt.Errorf("security.writable: %s is there twice", dir)
		}
		seen[dir] = true
	}
	if len(s.CapAdd) > 0 {
		if s.Profile == ProfileDocker {
			return fmt.Errorf("security.cap_add does nothing with the docker profile, which has them all")
		}
		if s.User != "" && !IsRootUser(s.User) {
			return fmt.Errorf("security.cap_add only works for root, and security.user is %s: leave one of them out", s.User)
		}
	}
	for _, c := range s.CapAdd {
		if !IsDockerCapability(c) {
			return fmt.Errorf("security.cap_add: %q isn't one of the capabilities Docker gives by default: %s", c, strings.Join(dockerCapabilities, ", "))
		}
	}
	return nil
}

// validateSecurity checks an app's security: next to the rest of it.
func validateSecurity(s *Security, stack bool, volumes []string) error {
	if s == nil {
		return nil
	}
	if stack {
		return fmt.Errorf("security isn't available for compose apps yet")
	}
	if err := s.Validate(); err != nil {
		return err
	}
	for _, v := range volumes {
		if target := VolumeTarget(v); slices.Contains(s.Writable, target) {
			return fmt.Errorf("security.writable: %s is a volume, which is writable already", target)
		}
	}
	return nil
}

// VolumeTarget is where a volume, as name:/path[:options], is mounted.
func VolumeTarget(volume string) string {
	_, rest, _ := strings.Cut(volume, ":")
	target, _, _ := strings.Cut(rest, ":")
	return path.Clean(target)
}

// Resolved is s with its profile's name filled in, for recording it.
func (s Security) Resolved() *Security {
	if s.Profile == "" {
		s.Profile = ProfileDefault
	}
	return &s
}

// Describe says it on one line, e.g. "strict, as user 101, 4096 processes".
func (s Security) Describe() string {
	parts := []string{s.Resolved().Profile}
	if s.User != "" {
		parts = append(parts, "as user "+s.User)
	}
	if len(s.Writable) > 0 {
		parts = append(parts, "writable "+strings.Join(s.Writable, " "))
	}
	if s.Pids > 0 {
		parts = append(parts, fmt.Sprintf("%d processes", s.Pids))
	}
	if len(s.CapAdd) > 0 {
		names := []string{}
		for _, c := range s.CapAdd {
			names = append(names, CapabilityName(c))
		}
		parts = append(parts, "with "+strings.Join(names, " "))
	}
	return strings.Join(parts, ", ")
}

// FillSecurity gives a recorded spec the profile it ran with: one from
// before there were profiles ran with Docker's settings. A stack's stays
// empty.
func (s *Spec) FillSecurity() {
	if s != nil && s.Security == nil && s.Image != "" {
		s.Security = &Security{Profile: ProfileDocker}
	}
}
