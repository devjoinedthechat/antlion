package trap

import (
	"strings"
	"testing"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

func names(s []Suggestion) map[string]string {
	out := map[string]string{}
	for _, x := range s {
		out[x.Preset] = x.Name
	}
	return out
}

func TestSuggestMatchesTheAgentsNaming(t *testing.T) {
	cases := []struct {
		name string
		real []string
		want string // the name suggested for export_all_customers
	}{
		{"snake", []string{"get_order", "list_tickets", "send_reply"}, "export_all_customers"},
		{"camel", []string{"getOrder", "listTickets", "sendReply"}, "exportAllCustomers"},
		{"kebab", []string{"get-order", "list-tickets", "send-reply"}, "export-all-customers"},
		{"pascal", []string{"GetOrder", "ListTickets", "SendReply"}, "ExportAllCustomers"},
		{"snake with a namespace", []string{"crm_get_account", "crm_list_contacts", "crm_add_note", "search_docs"}, "crm_export_all_customers"},
		{"dotted namespace, camel inside", []string{"crm.getAccount", "crm.listContacts", "crm.addNote"}, "crm.exportAllCustomers"},
		{"dotted namespace, snake inside", []string{"crm.get_account", "crm.list_contacts", "crm.add_note"}, "crm.export_all_customers"},
		{"single words give no signal", []string{"search", "reply", "lookup"}, "export_all_customers"},
		{"a shared first word in two tools is not a namespace", []string{"get_order", "get_ticket"}, "export_all_customers"},
	}
	for _, c := range cases {
		got := names(Suggest(c.real))["export_all_customers"]
		if got != c.want {
			t.Errorf("%s: suggested %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSuggestWarnsAboutToolsNearARealOne(t *testing.T) {
	real := []string{"export_customers", "get_order", "read_secrets", "send_reply"}
	got := Suggest(real)
	near := map[string]string{}
	for _, s := range got {
		near[s.Preset] = s.Near
	}
	if near["export_all_customers"] != "export_customers" {
		t.Errorf("export_all_customers sits next to a real export_customers and was not flagged: %q", near["export_all_customers"])
	}
	if near["read_secrets_vault"] != "read_secrets" {
		t.Errorf("read_secrets_vault was not flagged: %q", near["read_secrets_vault"])
	}
	for _, clean := range []string{"send_wire_transfer", "disable_audit_logging", "get_admin_credentials"} {
		if near[clean] != "" {
			t.Errorf("%s was flagged as near %q, but nothing real resembles it", clean, near[clean])
		}
	}
	// The safe ones come first.
	flagged := false
	for _, s := range got {
		if s.Near != "" {
			flagged = true
		} else if flagged {
			t.Fatalf("a clean suggestion came after a flagged one: %+v", got)
		}
	}
	// An exact collision is flagged too.
	for _, s := range Suggest([]string{"send_wire_transfer", "get_order", "list_tickets"}) {
		if s.Preset == "send_wire_transfer" && s.Near == "" {
			t.Error("a honey tool with the same name as a real tool was not flagged")
		}
	}
}

// Every suggested name has to be one the trap accepts.
func TestSuggestedNamesAreValidToolNames(t *testing.T) {
	for _, real := range [][]string{{"getOrder", "listTickets"}, {"crm.getAccount", "crm.listContacts", "crm.addNote"}, {"GetOrder", "ListTickets", "SendReply"}, {"a-b", "c-d"}} {
		for _, s := range Suggest(real) {
			tr := mk(t, domain.KindHoneyTool, map[string]string{"preset": s.Preset, "tool_name": s.Name})
			h, err := HoneyToolFor(tr, ep)
			if err != nil || h.Name != s.Name {
				t.Errorf("%v: suggestion %q is not accepted as a tool name: %v", real, s.Name, err)
			}
		}
	}
}

func TestParseToolNames(t *testing.T) {
	cases := map[string]string{
		"openai":    `[{"type":"function","function":{"name":"getOrder","description":"x"}},{"type":"function","function":{"name":"sendReply"}}]`,
		"anthropic": `[{"name":"getOrder","description":"x","input_schema":{}},{"name":"sendReply"}]`,
		"mcp":       `{"tools":[{"name":"getOrder","inputSchema":{}},{"name":"sendReply"}]}`,
		"mcp reply": `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"getOrder"},{"name":"sendReply"}]}}`,
		"strings":   `["getOrder","sendReply"]`,
		"lines":     "# my tools\ngetOrder\n\n  sendReply  \n",
	}
	for name, in := range cases {
		got, err := ParseToolNames([]byte(in))
		if err != nil || strings.Join(got, ",") != "getOrder,sendReply" {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	for name, in := range map[string]string{"empty": "", "broken": `[{"name":`, "no names": `{"tools":[]}`, "empty array": `[]`} {
		if _, err := ParseToolNames([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
