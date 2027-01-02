package cmdb

import (
	"strings"

	"gorm.io/gorm"
)

const (
	nodeUID     = "node_uid"
	nodeHostRef = "host_reference"
	nodeUnknown = "unknown"
	// Manage's nodeRow uses this reserved prefix and the bound host UUID
	// when the optional Node API has not supplied a Kubernetes UID.
	nodeBridgePrefix = "k8snode-"
)

// Derive provenance on read so older observations keep their keys, history
// and relationships. Even a native UID says nothing about readiness.
func (c CI) nodeIdentity() string {
	if c.Type != "k8s_node" || !c.Discovered {
		return ""
	}
	uid, _ := c.Attributes["manage_k8s_uid"].(string)
	host, _ := c.Attributes["manage_resource_id"].(string)
	switch {
	case strings.Trim(uid, " ") == "":
		return nodeUnknown
	case !strings.HasPrefix(uid, nodeBridgePrefix):
		return nodeUID
	case host != "" && uid == nodeBridgePrefix+host:
		return nodeHostRef
	default:
		return nodeUnknown
	}
}

// Classify before pagination on the existing department-scoped query.
// Both the JSON type and the exact case of the host identifier matter.
func (s *Store) filterNodeIdentity(q *gorm.DB, f Filter) (*gorm.DB, error) {
	switch f.NodeIdentity {
	case "":
		return q, nil
	case nodeHostRef, nodeUID, nodeUnknown:
	default:
		return nil, Bad("未知节点标识类型")
	}
	if f.Unassigned || (f.Type != "" && f.Type != "k8s_node") {
		return nil, Bad("节点标识仅适用于 Kubernetes 节点记录")
	}
	q = q.Where("ci.type_id = ? AND ci.discovered = ?", s.typeID("k8s_node"), true)
	// Only these two constant paths are used, never a request field.
	attr := func(key string) string {
		path := "'$." + key + "'"
		value := "JSON_EXTRACT(ci.attributes, " + path + ")"
		if q.Name() == "mysql" {
			return "(CASE WHEN JSON_TYPE(" + value + ") = 'STRING' THEN BINARY JSON_UNQUOTE(" + value + ") END)"
		}
		return "(CASE WHEN JSON_TYPE(ci.attributes, " + path + ") = 'text' THEN " + value + " END)"
	}
	uid, host := attr("manage_k8s_uid"), attr("manage_resource_id")
	clause := "CASE WHEN " + uid + " IS NULL OR TRIM(" + uid + ") = '' THEN ? " +
		"WHEN SUBSTR(" + uid + ", 1, ?) <> ? THEN ? " +
		"WHEN " + host + " <> '' AND SUBSTR(" + uid + ", ?) = " + host + " THEN ? " +
		"ELSE ? END = ?"
	return q.Where(clause, nodeUnknown, len(nodeBridgePrefix), nodeBridgePrefix, nodeUID, len(nodeBridgePrefix)+1, nodeHostRef, nodeUnknown, f.NodeIdentity), nil
}
