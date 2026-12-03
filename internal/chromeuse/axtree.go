package chromeuse

import (
	"fmt"
	"strings"
)

type axNode struct {
	NodeID           string    `json:"nodeId"`
	Ignored          bool      `json:"ignored"`
	Role             *axValue  `json:"role"`
	Name             *axValue  `json:"name"`
	Value            *axValue  `json:"value"`
	Description      *axValue  `json:"description"`
	BackendDOMNodeID int       `json:"backendDOMNodeId"`
	ChildIDs         []string  `json:"childIds"`
	Properties       []axProp  `json:"properties"`
}

type axValue struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

type axProp struct {
	Name  string   `json:"name"`
	Value *axValue `json:"value"`
}

func (v *axValue) str() string {
	if v == nil || v.Value == nil {
		return ""
	}
	switch x := v.Value.(type) {
	case string:
		return strings.TrimSpace(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

var interactiveRoles = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true,
	"combobox": true, "checkbox": true, "radio": true, "switch": true,
	"menuitem": true, "menuitemcheckbox": true, "menuitemradio": true,
	"tab": true, "option": true, "slider": true, "spinbutton": true,
	"treeitem": true,
}

var skippedRoles = map[string]bool{
	"none": true, "generic": true, "InlineTextBox": true, "LineBreak": true,
	"LayoutTable": true, "LayoutTableRow": true, "LayoutTableCell": true,
}

// buildAXSnapshot formats CDP Accessibility.getFullAXTree nodes into a compact,
// token-friendly indented outline and returns the ref -> backendDOMNodeId map.
func buildAXSnapshot(nodes []axNode, maxLines int) (string, map[string]int) {
	if maxLines <= 0 {
		maxLines = 250
	}
	byID := make(map[string]axNode, len(nodes))
	for _, n := range nodes {
		byID[n.NodeID] = n
	}
	refs := make(map[string]int)
	var lines []string
	refCount := 0

	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		if len(lines) >= maxLines {
			return
		}
		n, ok := byID[id]
		if !ok {
			return
		}
		role := n.Role.str()
		name := n.Name.str()
		val := n.Value.str()

		emit := !n.Ignored && role != "" && !skippedRoles[role]
		if emit && role == "StaticText" && name == "" {
			emit = false
		}
		nextDepth := depth
		if emit {
			var b strings.Builder
			indent := min(depth, 8)
			for i := 0; i < indent; i++ {
				b.WriteString("  ")
			}
			if n.BackendDOMNodeID > 0 && (interactiveRoles[role] || name != "" && role != "StaticText" && role != "RootWebArea") {
				refCount++
				ref := fmt.Sprintf("e%d", refCount)
				refs[ref] = n.BackendDOMNodeID
				fmt.Fprintf(&b, "[%s] ", ref)
			}
			b.WriteString(role)
			if name != "" {
				fmt.Fprintf(&b, " %q", truncateText(name, 120))
			}
			if val != "" && val != name {
				fmt.Fprintf(&b, " value=%q", truncateText(val, 100))
			}
			for _, p := range n.Properties {
				switch p.Name {
				case "focused", "checked", "selected", "disabled", "expanded":
					if p.Value.str() == "true" {
						fmt.Fprintf(&b, " %s", p.Name)
					}
				}
			}
			lines = append(lines, b.String())
			nextDepth = depth + 1
		}
		for _, cid := range n.ChildIDs {
			walk(cid, nextDepth)
			if len(lines) >= maxLines {
				return
			}
		}
	}

	if len(nodes) > 0 {
		walk(nodes[0].NodeID, 0)
	}
	if len(lines) >= maxLines {
		lines = append(lines, fmt.Sprintf("... (truncated at %d nodes)", maxLines))
	}
	if len(lines) == 0 {
		return "(empty page)", refs
	}
	return strings.Join(lines, "\n"), refs
}

func truncateText(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "..."
}
