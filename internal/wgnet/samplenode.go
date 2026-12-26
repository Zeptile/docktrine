package wgnet

// Sample is what `docktrine-wg sample` prints.
type Sample struct {
	// Between addresses on the node's bridges
	Flows []Flow `json:"flows"`
	// From the bridges to the node itself. Nil when it couldn't be seen: an
	// agent from before this, or NodeError
	Node      []NodeFlow `json:"node"`
	NodeError string     `json:"node_error,omitempty"`
	// What they tried and the node's firewall, or Docktrine's chains there,
	// dropped, on ports that something listens on
	Refused []NodeFlow `json:"refused,omitempty"`
	// The node's own addresses that its containers have as their resolver
	Resolvers []string `json:"resolvers,omitempty"`
}

// NodeFlow is a connection from a bridge that the node itself answered: it
// went through the host's INPUT, not on to a container.
type NodeFlow struct {
	Protocol string `json:"protocol"`
	Client   string `json:"client"`
	// The address the client dialed
	Address string `json:"address"`
	// The node's port, after any redirect, as INPUT's rules see it
	Port int `json:"port"`
}
