package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestBatchProtocolValidationIdentifiesEveryConflictAndLeavesUnchangedModelsAlone(t *testing.T) {
	s, a, _ := bindingFixture(t, "https://site.example")
	ctx := context.Background()
	if _, err := s.control.db.Exec(`INSERT INTO console_sub_targets(account_id,group_id,name,platform,active) VALUES($1,1,'group','openai',true)`, a.ID); err != nil {
		t.Fatal(err)
	}
	result := subResult{Model: "new-model", Availability: subProbe{Status: "success", Protocol: "responses"}}
	if _, err := s.control.db.Exec(`INSERT INTO console_sub_models(account_id,group_id,model,state,result) VALUES($1,1,'new-model','done',$2)`, a.ID, mustJSON(result)); err != nil {
		t.Fatal(err)
	}
	in := channelBatchInput{Part: "optimize"}
	catalogs := map[string][]batchCatalogRow{"key": {}}
	for provider, engine := range map[string]string{"compatible": "codex", "wrong-chat": "gpt", "wrong-messages": "claude"} {
		in.Targets = append(in.Targets, channelBatchTarget{Key: "key", Provider: provider, Account: a.ID, Group: 1, Current: map[string]string{"old": "old"}, Models: map[string]string{"old": "old", "new-model": "new-model"}})
		catalogs["key"] = append(catalogs["key"], batchCatalogRow{Provider: provider, Model: "old", Engine: engine})
	}
	err := s.validateBatchProtocols(ctx, in, catalogs, nil)
	if err == nil {
		t.Fatal("mixed protocols accepted")
	}
	for _, text := range []string{"wrong-chat · new-model：当前 Chat Completions，检测 Responses / Codex", "wrong-messages · new-model：当前 Claude Messages，检测 Responses / Codex", "未提交任何变更"} {
		if !strings.Contains(err.Error(), text) {
			t.Fatal(err)
		}
	}
	if strings.Contains(err.Error(), "compatible") {
		t.Fatal("compatible channel incorrectly accused", err)
	}
	for i := range in.Targets {
		in.Targets[i].Models = in.Targets[i].Current
	}
	if err = s.validateBatchProtocols(ctx, in, catalogs, nil); err != nil {
		t.Fatal("unchanged models rejected", err)
	}
	in.Targets[0].Models = map[string]string{}
	if err = s.validateBatchProtocols(ctx, in, catalogs, nil); err != nil {
		t.Fatal("removal rejected", err)
	}
}

func TestChannelProtocolPartitionAndSplitPreservesRules(t *testing.T) {
	models := map[string]string{"gpt-6-luna": "gpt-6-luna", "gpt-alias": "claude-fable-5"}
	parts, err := partitionChannelModels(models, map[string]string{"gpt-6-luna": "responses", "claude-fable-5": "messages"})
	if err != nil || len(parts) != 2 {
		t.Fatal(parts, err)
	}
	root := subProviderName("account", 7, "key")
	old := retainedChannel{Provider: root, KeyID: "key", Key: "fixture", Models: []string{"gpt-6-luna", "gpt-alias"}}
	doc := map[string]any{"engine": "gpt", "base_url": "https://site.test/prefix/v1/responses", "api": []string{"fixture"}, "preferences": map[string]any{"cooldown_period": 33}}
	snapshot := retainedSnapshot{Channels: []retainedChannel{old}, Settings: map[string]json.RawMessage{}, Rules: []retainedRule{
		{KeyID: "key", Order: []string{"first", root, "last"}, Disabled: []string{root}},
		{KeyID: "key", Model: "gpt-alias", Order: []string{root, "last"}, Disabled: []string{root}},
	}}
	snapshot.Routing = json.RawMessage(mustJSON(map[string]any{"last_operation": "last", "keys": map[string]any{"caller": map[string]any{"models": map[string]string{"gpt-alias": "alias-group", "removed": "removed-group"}}}, "groups": map[string]any{
		"alias-group":   map[string]any{"model": "gpt-alias", "name": "Alias", "channels": []string{"other", root}, "disabled": []string{root}},
		"removed-group": map[string]any{"model": "removed", "name": "Removed", "channels": []string{root}, "disabled": []string{root}},
		"default-group": map[string]any{"model": "gpt-6-luna", "name": "untouched", "channels": []string{}, "imported_owner": "key"},
	}}))
	channels, err := splitProtocolChannel(&snapshot, old, doc, parts)
	if err != nil || len(channels) != 2 {
		t.Fatal(channels, err)
	}
	if channels[0].Provider != root || channels[0].Base != "https://site.test/prefix/v1/responses" || channels[1].Base != "https://site.test/prefix/v1/messages" {
		t.Fatal(channels)
	}
	if !reflect.DeepEqual(snapshot.Rules[0].Disabled, []string{root, root + "--messages"}) || !reflect.DeepEqual(snapshot.Rules[1].Order, []string{root + "--messages", "last"}) {
		t.Fatal(snapshot.Rules)
	}
	var routing struct {
		Last   string `json:"last_operation"`
		Keys   map[string]struct{ Models map[string]string }
		Groups map[string]struct {
			Name, Model, ImportedOwner string
			Channels, Disabled         []string
		}
	}
	if err := json.Unmarshal(snapshot.Routing, &routing); err != nil || routing.Last != "last" ||
		!reflect.DeepEqual(routing.Keys["caller"].Models, map[string]string{"gpt-alias": "alias-group", "removed": "removed-group"}) ||
		!reflect.DeepEqual(routing.Groups["alias-group"].Channels, []string{"other", root + "--messages"}) ||
		!reflect.DeepEqual(routing.Groups["alias-group"].Disabled, []string{root + "--messages"}) ||
		!reflect.DeepEqual(routing.Groups["removed-group"].Channels, []string{}) ||
		!reflect.DeepEqual(routing.Groups["removed-group"].Disabled, []string{}) ||
		!strings.Contains(string(snapshot.Routing), `"imported_owner":"key"`) {
		t.Fatal("invalid routing group references", routing, err)
	}
	for _, channel := range channels {
		var result map[string]any
		_ = json.Unmarshal(channel.Definition, &result)
		if _, exists := result["engine"]; exists {
			t.Fatal("engine inference must be delegated to the gateway")
		}
		if result["preferences"].(map[string]any)["cooldown_period"] != float64(33) {
			t.Fatal("settings lost")
		}
	}
	if !matchesSubProvider(root+"--messages", "account", 7, "key") || matchesSubProvider(root+"--messages", "account", 7, "other") || matchesSubProvider(root+"--arbitrary", "account", 7, "key") {
		t.Fatal("provider ownership mismatch")
	}
	if _, err = partitionChannelModels(map[string]string{"unknown": "unknown"}, nil); err == nil {
		t.Fatal("unknown protocol silently inferred")
	}
	if _, err = partitionChannelModels(map[string]string{"claude": "claude-fable-5"}, map[string]string{"claude-fable-5": "chat"}); err != nil {
		t.Fatal(err)
	}
}

func TestProtocolChangesProtectManualOverrides(t *testing.T) {
	for _, path := range []string{"/engine", "/base_url"} {
		for _, raw := range []string{`{"set":{"` + path + `":"custom"}}`, `{"remove":["` + path + `"]}`} {
			if !hasChannelProtocolOverride(retainedSnapshot{Settings: map[string]json.RawMessage{"channel": json.RawMessage(raw)}}, "channel") {
				t.Fatal("manual override not protected")
			}
		}
	}
}

func TestRetiredChannelProtocolRepairHasNoRoute(t *testing.T) {
	w := httptest.NewRecorder()
	(&Service{}).controlHandler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/sources/test/channel-protocol-repair", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("retired protocol repair route returned %d", w.Code)
	}
}

// Decode model mappings from gateway fixtures to assert their saved state.
func protocolDocumentModels(document map[string]any) (map[string]string, error) {
	var items []any
	if decodeMap(document["model"], &items) != nil {
		return nil, errors.New("invalid model definition")
	}
	models := map[string]string{}
	for _, item := range items {
		switch value := item.(type) {
		case string:
			models[value] = value
		case map[string]any:
			for upstream, raw := range value {
				name, ok := raw.(string)
				if !ok {
					return nil, errors.New("invalid model alias")
				}
				models[name] = upstream
			}
		default:
			return nil, errors.New("invalid model definition")
		}
	}
	return models, nil
}

func TestCatalogProtocolUsesGatewayEngineNotModelOrProviderSuffix(t *testing.T) {
	rows := []batchCatalogRow{
		{Provider: "auto", Model: "claude-fable-5", Engine: "codex"},
		{Provider: "custom--responses", Model: "gpt-6-luna", Engine: "claude"},
		{Provider: "missing", Model: "gpt-6-luna"},
	}
	for provider, expected := range map[string]string{"auto": "responses", "custom--responses": "messages", "missing": "", "absent": ""} {
		if actual := catalogChannelProtocol(rows, provider); actual != expected {
			t.Fatalf("provider %s: got %q, want %q", provider, actual, expected)
		}
	}
}

func TestProtocolSplitRejectsConflictingSiblingOrSuffix(t *testing.T) {
	parts, _ := partitionChannelModels(map[string]string{"gpt-6-luna": "gpt-6-luna", "claude-fable-5": "claude-fable-5"}, map[string]string{"gpt-6-luna": "responses", "claude-fable-5": "messages"})
	old := retainedChannel{Provider: "root", Models: []string{"gpt-6-luna"}}
	document := map[string]any{"engine": "codex", "base_url": "https://site.test/v1/responses"}
	snapshot := retainedSnapshot{Channels: []retainedChannel{old, {Provider: "root--messages"}}}
	if _, err := splitProtocolChannel(&snapshot, old, document, parts); err == nil {
		t.Fatal("existing protocol sibling overwritten")
	}
	old.Provider = "root--messages"
	parts, _ = partitionChannelModels(map[string]string{"gpt-6-luna": "gpt-6-luna"}, map[string]string{"gpt-6-luna": "responses"})
	if _, err := splitProtocolChannel(&snapshot, old, document, parts); err == nil {
		t.Fatal("protocol suffix changed meaning")
	}
}

func TestImportedMessagesExclusionSurvivesProtocolChanges(t *testing.T) {
	for _, group := range []subRemoteGroup{
		{ID: 1, Platform: "openai", AllowMessagesDispatch: new(bool)},
		{ID: 2, Platform: "openai"},
		{ID: 3, Platform: "composite", AllowMessagesDispatch: new(bool)},
	} {
		access, err := readSubGroupAccess([]subRemoteGroup{group}, group.ID, 0, nil)
		if err != nil || !access.Available {
			t.Fatal(err, access)
		}
		doc := siteRoutingKey{secret: "fixture", messagesDisabled: access.messagesDisabled}.document("https://site.example/v1/responses")
		spec, _ := protocolSpec("messages")
		part := protocolPartition{spec, map[string]string{"alias": "model"}}
		if _, err := protocolChannel(retainedChannel{}, doc, "site--messages", part); (err != nil) != (group.ID == 1) {
			t.Fatal("unexpected Messages split decision", group.ID, err)
		}
		doc["base_url"] = "https://site.example/v1/messages"
		if _, err := protocolChannel(retainedChannel{}, doc, "existing", part); err != nil {
			t.Fatal("existing Messages route could not be edited", err)
		}
	}
}
