package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
)

var errJSONUnparseable = errors.New("mcp: config file is not valid JSON; it was left unchanged")

// Keys that only make sense for one transport. Switching transport drops
// the other side's keys; every other key is kept as it was.
var (
	jsonStdioKeys  = []string{"command", "args", "cwd"}
	jsonURLKeys    = []string{"url", "serverUrl", "httpUrl"}
	jsonRemoteKeys = append(slices.Clone(jsonURLKeys), "headers")
)

// readJSONRoot parses a JSON config. A missing or empty file is an empty
// object. Numbers stay json.Number so large values survive a rewrite.
func readJSONRoot(path string) (map[string]any, error) {
	src, err := readOptionalFile(path)
	if err != nil {
		return nil, err
	}
	root := map[string]any{}
	if strings.TrimSpace(src) == "" {
		return root, nil
	}
	dec := json.NewDecoder(strings.NewReader(src))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil || root == nil {
		return nil, errJSONUnparseable
	}
	return root, nil
}

func writeJSONRoot(path string, root map[string]any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return err
	}
	return writeAgentConfig(path, buf.Bytes())
}

func jsonServers(root map[string]any) map[string]any {
	servers, _ := root["mcpServers"].(map[string]any)
	return servers
}

func readJSONMCPServers(path string) ([]MCPServerEntry, error) {
	root, err := readJSONRoot(path)
	if err != nil {
		return nil, err
	}
	servers := jsonServers(root)
	out := make([]MCPServerEntry, 0, len(servers))
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		if obj, ok := servers[name].(map[string]any); ok {
			out = append(out, entryFromJSON(name, obj))
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func entryFromJSON(name string, obj map[string]any) MCPServerEntry {
	e := MCPServerEntry{Name: name}
	e.Command, _ = obj["command"].(string)
	for _, k := range jsonURLKeys {
		if v, _ := obj[k].(string); v != "" {
			e.URL = v
			break
		}
	}
	if arr, ok := obj["args"].([]any); ok {
		for _, a := range arr {
			if str, ok := a.(string); ok {
				e.Args = append(e.Args, str)
			}
		}
	}
	if envMap, ok := obj["env"].(map[string]any); ok && len(envMap) > 0 {
		e.Env = map[string]string{}
		for k, v := range envMap {
			if str, ok := v.(string); ok {
				e.Env[k] = str
			}
		}
	}
	return e
}

// mergeJSONServer returns prev updated with the fields entry sets. Headers,
// env keys the entry does not name, the sse transport type, timeouts and
// unknown keys are all kept. prev is not modified.
//
// exact is for the edit form, which shows the server's args and env in
// full: they are then written as given, so what the user removed goes.
func mergeJSONServer(prev map[string]any, e MCPServerEntry, antigravity, exact bool) map[string]any {
	obj := maps.Clone(prev)
	if obj == nil {
		obj = map[string]any{}
	}
	typ, _ := obj["type"].(string)
	if e.Command != "" {
		deleteKeys(obj, jsonRemoteKeys)
		if typ == "http" || typ == "sse" {
			delete(obj, "type")
		}
		obj["command"] = e.Command
		if len(e.Args) > 0 {
			obj["args"] = slices.Clone(e.Args)
		} else if exact {
			delete(obj, "args")
		}
	} else {
		deleteKeys(obj, jsonStdioKeys)
		key := jsonURLKey(obj, antigravity)
		moved := jsonServerURL(obj) != e.URL
		deleteKeys(obj, jsonURLKeys)
		obj[key] = e.URL
		// The transport set for this URL stays, as the user may have chosen
		// it; a new entry, a stdio one, or one whose URL moved gets the
		// transport its URL names.
		if !antigravity && (moved || (typ != "http" && typ != "sse")) {
			obj["type"] = remoteMCPTransport(e.URL)
		}
	}
	mergeJSONEnv(obj, e.Env, exact)
	return obj
}

// mergeJSONEnv adds env to the server's own, or with exact replaces it, so
// a key the user removed in the edit form goes.
func mergeJSONEnv(obj map[string]any, env map[string]string, exact bool) {
	next := map[string]any{}
	if prev, ok := obj["env"].(map[string]any); ok && !exact {
		maps.Copy(next, prev)
	}
	for k, v := range env {
		next[k] = v
	}
	if len(next) == 0 {
		if exact {
			delete(obj, "env")
		}
		return
	}
	obj["env"] = next
}

// jsonURLKey keeps whichever URL key the entry already uses. Antigravity
// documents serverUrl (url also works); Claude uses url.
func jsonURLKey(obj map[string]any, antigravity bool) string {
	if !antigravity {
		return "url"
	}
	if _, ok := obj["url"]; ok {
		if _, has := obj["serverUrl"]; !has {
			return "url"
		}
	}
	return "serverUrl"
}

func deleteKeys(obj map[string]any, keys []string) {
	for _, k := range keys {
		delete(obj, k)
	}
}

// upsertJSONMCPServer merges entry into path. base, when set, is the
// entry's previous definition from another file; it is used only when
// path has none.
func upsertJSONMCPServer(path string, entry MCPServerEntry, antigravity, exact bool, base map[string]any) error {
	root, err := readJSONRoot(path)
	if err != nil {
		return err
	}
	servers := maps.Clone(jsonServers(root))
	if servers == nil {
		servers = map[string]any{}
	}
	prev, ok := servers[entry.Name].(map[string]any)
	if !ok {
		prev = base
	}
	servers[entry.Name] = mergeJSONServer(prev, entry, antigravity, exact)
	next := maps.Clone(root)
	next["mcpServers"] = servers
	return writeJSONRoot(path, next)
}

// jsonServerObject returns the raw definition of name in path, if any.
func jsonServerObject(path, name string) map[string]any {
	if path == "" {
		return nil
	}
	root, err := readJSONRoot(path)
	if err != nil {
		return nil
	}
	obj, _ := jsonServers(root)[name].(map[string]any)
	return obj
}

func deleteJSONMCPServer(path, name string) error {
	if path == "" {
		return nil
	}
	root, err := readJSONRoot(path)
	if err != nil {
		return err
	}
	servers := jsonServers(root)
	if _, exists := servers[name]; !exists {
		return nil
	}
	next := maps.Clone(servers)
	delete(next, name)
	out := maps.Clone(root)
	out["mcpServers"] = next
	return writeJSONRoot(path, out)
}

// remoteMCPTransport is the transport a remote server's URL names: an
// endpoint ending in /sse speaks SSE, any other Streamable HTTP.
func remoteMCPTransport(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil {
		p := strings.TrimRight(strings.ToLower(u.Path), "/")
		if strings.HasSuffix(p, "/sse") {
			return "sse"
		}
	}
	return "http"
}

// jsonServerURL is the URL a server entry has now, under any of its keys.
func jsonServerURL(obj map[string]any) string {
	for _, k := range jsonURLKeys {
		if v, ok := obj[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}
