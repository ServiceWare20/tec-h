package codexproto

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const schemaDir = "../testdata/codex-schema-" + Version

func loadSchema(t *testing.T, file string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(schemaDir, file))
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return s
}

// objects resolves node through $ref, anyOf, oneOf, allOf and array items to the object schemas it can be.
func objects(root, node map[string]any, seen int) []map[string]any {
	if seen > 20 {
		return nil
	}
	if ref, ok := node["$ref"].(string); ok {
		def, _ := root["definitions"].(map[string]any)[strings.TrimPrefix(ref, "#/definitions/")].(map[string]any)
		return objects(root, def, seen+1)
	}
	var out []map[string]any
	if _, ok := node["properties"]; ok {
		out = append(out, node)
	}
	for _, k := range []string{"anyOf", "oneOf", "allOf"} {
		for _, v := range asList(node[k]) {
			out = append(out, objects(root, v, seen+1)...)
		}
	}
	if items, ok := node["items"].(map[string]any); ok {
		out = append(out, objects(root, items, seen+1)...)
	}
	return out
}

func asList(v any) []map[string]any {
	var out []map[string]any
	for _, x := range asAny(v) {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func asAny(v any) []any { l, _ := v.([]any); return l }

// checkFields fails for every json tag of typ (recursing into struct, pointer and slice fields)
// that no object schema of node has as a property.
func checkFields(t *testing.T, file string, root, node map[string]any, typ reflect.Type, path string) {
	t.Helper()
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct || typ == reflect.TypeFor[json.RawMessage]() {
		return
	}
	objs := objects(root, node, 0)
	for i := range typ.NumField() {
		f := typ.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		var prop map[string]any
		for _, o := range objs {
			if p, ok := o["properties"].(map[string]any)[name].(map[string]any); ok {
				prop = p
				break
			}
		}
		if prop == nil {
			t.Errorf("%s: %s%s is not a property in the schema", file, path, name)
			continue
		}
		checkFields(t, file, root, prop, f.Type, path+name+".")
	}
}

// methods lists every "method" enum value in a request or notification union file.
func methods(node any, out *[]string) {
	switch n := node.(type) {
	case map[string]any:
		if m, ok := n["method"].(map[string]any); ok {
			for _, e := range asAny(m["enum"]) {
				*out = append(*out, e.(string))
			}
		}
		for _, v := range n {
			methods(v, out)
		}
	case []any:
		for _, v := range n {
			methods(v, out)
		}
	}
}

// TestCodexTypesMatchSchema fails when codex renames a field or method the driver uses.
func TestCodexTypesMatchSchema(t *testing.T) {
	types := []struct {
		v    any
		file string
	}{
		{InitializeParams{}, "v1/InitializeParams.json"},
		{InitializeResponse{}, "v1/InitializeResponse.json"},
		{ThreadStartParams{}, "v2/ThreadStartParams.json"},
		{ThreadResponse{}, "v2/ThreadStartResponse.json"},
		{ThreadResumeParams{}, "v2/ThreadResumeParams.json"},
		{ThreadResponse{}, "v2/ThreadResumeResponse.json"},
		{TurnStartParams{}, "v2/TurnStartParams.json"},
		{TurnStartResponse{}, "v2/TurnStartResponse.json"},
		{TurnInterruptParams{}, "v2/TurnInterruptParams.json"},
		{RequestParams{}, "CommandExecutionRequestApprovalParams.json"},
		{RequestParams{}, "FileChangeRequestApprovalParams.json"},
		{RequestParams{}, "PermissionsRequestApprovalParams.json"},
		{RequestParams{}, "ToolRequestUserInputParams.json"},
		{TurnNotification{}, "v2/TurnStartedNotification.json"},
		{TurnNotification{}, "v2/TurnCompletedNotification.json"},
		{ItemNotification{}, "v2/ItemStartedNotification.json"},
		{ItemNotification{}, "v2/ItemCompletedNotification.json"},
		{RateLimitsNotification{}, "v2/AccountRateLimitsUpdatedNotification.json"},
		{TokenUsageNotification{}, "v2/ThreadTokenUsageUpdatedNotification.json"},
	}
	for _, c := range types {
		root := loadSchema(t, c.file)
		checkFields(t, c.file, root, root, reflect.TypeOf(c.v), "")
	}

	for file, want := range map[string][]string{
		"ClientRequest.json":      {MethodInitialize, MethodThreadStart, MethodThreadResume, MethodTurnStart, MethodTurnInterrupt},
		"ClientNotification.json": {NotifyInitialized},
		"ServerRequest.json":      {MethodCommandApproval, MethodFileChangeApproval, MethodPermissionsApproval, MethodUserInput, MethodAuthTokensRefresh},
		"ServerNotification.json": {NotifyTurnStarted, NotifyTurnCompleted, NotifyItemStarted, NotifyItemCompleted, NotifyRateLimits, NotifyTokenUsage},
	} {
		var got []string
		methods(loadSchema(t, file), &got)
		for _, m := range want {
			if !slices.Contains(got, m) {
				t.Errorf("%s: method %q is not in the schema", file, m)
			}
		}
	}
}

// The checker itself must catch a renamed field, or the test above proves nothing.
func TestCodexSchemaCheckCatchesRename(t *testing.T) {
	type renamed struct {
		ThreadID string `json:"thread_id"`
	}
	root := loadSchema(t, "v2/TurnInterruptParams.json")
	inner := &testing.T{}
	checkFields(inner, "x", root, root, reflect.TypeFor[renamed](), "")
	if !inner.Failed() {
		t.Fatal("a json tag missing from the schema passed")
	}
}

// Every line of the 1A live capture decodes into the driver's types with the fields it needs set.
func TestCodexLiveFixtureDecodes(t *testing.T) {
	f, err := os.Open("../testdata/live/codex-" + Version + "/stdout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, MaxLine)
	seen := map[string]int{}
	for n := 1; sc.Scan(); n++ {
		var m Message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line %d: %v", n, err)
		}
		bad := func(what string) { t.Errorf("line %d %s: %s missing", n, m.Method, what) }
		seen[m.Method]++
		switch m.Method {
		case "":
			if m.ID == nil || m.Result == nil {
				bad("id/result")
			}
		case MethodCommandApproval, MethodFileChangeApproval, MethodPermissionsApproval, MethodUserInput:
			var p RequestParams
			if json.Unmarshal(m.Params, &p) != nil || m.ID == nil || p.ThreadID == "" {
				bad("id/threadId")
			}
		case NotifyTurnStarted, NotifyTurnCompleted:
			var p TurnNotification
			if json.Unmarshal(m.Params, &p) != nil || p.ThreadID == "" || p.Turn.ID == "" || p.Turn.Status == "" {
				bad("threadId/turn")
			}
		case NotifyItemStarted, NotifyItemCompleted:
			var p ItemNotification
			if json.Unmarshal(m.Params, &p) != nil || p.ThreadID == "" || p.Item.Type == "" || p.Item.ID == "" {
				bad("threadId/item")
			}
			if p.Item.Type == "subAgentActivity" && p.Item.AgentThreadID == "" {
				bad("agentThreadId")
			}
		case NotifyRateLimits:
			var p RateLimitsNotification
			if json.Unmarshal(m.Params, &p) != nil || p.RateLimits.Primary == nil || p.RateLimits.Primary.ResetsAt == 0 {
				bad("rateLimits.primary")
			}
		case NotifyTokenUsage:
			var p TokenUsageNotification
			if json.Unmarshal(m.Params, &p) != nil || p.ThreadID == "" || p.TokenUsage.Last.TotalTokens == 0 || p.TokenUsage.ModelContextWindow == 0 {
				bad("tokenUsage")
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{MethodCommandApproval, NotifyTurnStarted, NotifyTurnCompleted, NotifyItemCompleted, NotifyRateLimits, NotifyTokenUsage} {
		if seen[m] == 0 {
			t.Errorf("live capture has no %s line", m)
		}
	}
}
