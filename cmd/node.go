package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/wyx2685/v2node/common/instance"
	"github.com/wyx2685/v2node/conf"
)

// One machine commonly serves several nodes from one config, and the panel hands
// out one install command per node. Writing the config from scratch each time
// would drop every node installed before, so adding a node merges into the
// existing file instead. It lives here, in the agent, because the installer
// cannot assume jq or python exist on a fresh VPS.
var (
	addConfigPath string
	addAPIHost    string
	addNodeID     int
	addAPIKey     string
	addTimeout    int
	addReportKey  string
)

var nodeCommand = cobra.Command{
	Use:   "node",
	Short: "Manage the nodes in the config file",
}

var nodeAddCommand = cobra.Command{
	Use:   "add",
	Short: "Add a node to the config file, replacing one with the same NodeID",
	RunE:  nodeAddHandle,
	Args:  cobra.NoArgs,
}

func init() {
	f := nodeAddCommand.Flags()
	f.StringVarP(&addConfigPath, "config", "c", instance.ConfigDir()+"/config.json", "config file path")
	f.StringVar(&addAPIHost, "api-host", "", "panel URL")
	f.IntVar(&addNodeID, "node-id", 0, "node id")
	f.StringVar(&addAPIKey, "api-key", "", "panel api key")
	f.IntVar(&addTimeout, "timeout", 15, "request timeout")
	f.StringVar(&addReportKey, "report-key", "", "MosVPN per-node heartbeat key")

	nodeCommand.AddCommand(&nodeAddCommand)
	command.AddCommand(&nodeCommand)
}

func nodeAddHandle(_ *cobra.Command, _ []string) error {
	if addAPIHost == "" || addNodeID <= 0 || addAPIKey == "" {
		return fmt.Errorf("--api-host, --node-id and --api-key are required")
	}

	updated := false
	count := 0
	err := conf.EditJSON(addConfigPath, true, func(doc map[string]any) error {
		nodes, err := nodeList(doc)
		if err != nil {
			return err
		}
		for _, existing := range nodes {
			node, ok := existing.(map[string]any)
			if ok && conf.SameNodeID(node["NodeID"], addNodeID) {
				applyNode(node)
				updated = true
				break
			}
		}
		if !updated {
			entry := map[string]any{}
			applyNode(entry)
			nodes = append(nodes, entry)
		}
		doc["Nodes"] = nodes
		count = len(nodes)
		return nil
	})
	if err != nil {
		return err
	}

	action := "added"
	if updated {
		action = "updated"
	}
	fmt.Printf("node %d %s in %s (%d node(s) total)\n", addNodeID, action, addConfigPath, count)

	return nil
}

// nodeList returns the existing Nodes array. A Nodes key of the wrong shape is
// an error rather than an empty list: treating it as empty would silently
// discard every node already installed on this machine.
func nodeList(doc map[string]any) ([]any, error) {
	raw, present := doc["Nodes"]
	if !present || raw == nil {
		return nil, nil
	}
	nodes, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("config key \"Nodes\" is %T, not a list; refusing to touch it", raw)
	}

	return nodes, nil
}

// applyNode writes the fields this command owns, leaving every other key alone.
func applyNode(node map[string]any) {
	node["ApiHost"] = addAPIHost
	node["NodeID"] = addNodeID
	node["ApiKey"] = addAPIKey
	if addReportKey != "" {
		node["MosvpnKey"] = addReportKey
	}
	if _, ok := node["Timeout"]; !ok {
		node["Timeout"] = addTimeout
	}
}
