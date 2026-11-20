package ui

import (
	"html/template"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

// Icons are drawn on a 16-unit grid with one stroke weight, so they sit at
// the same visual weight as the text beside them.
const iconOpen = `<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">`

var icons = map[string]string{
	"mark":     `<path d="M1.7 3.7 8 13.3l6.3-9.6"/><path d="M5.1 3.7 8 8.1l2.9-4.4"/>`,
	"overview": `<rect x="2" y="2" width="5" height="5" rx="1.2"/><rect x="9" y="2" width="5" height="5" rx="1.2"/><rect x="2" y="9" width="5" height="5" rx="1.2"/><rect x="9" y="9" width="5" height="5" rx="1.2"/>`,
	"traps":    `<path d="M2 4 8 13l6-9"/><path d="M5.4 4 8 8l2.6-4"/>`,
	"map":      `<circle cx="3.5" cy="4" r="1.7"/><circle cx="12.5" cy="4" r="1.7"/><circle cx="8" cy="12" r="1.7"/><path d="M5.2 4h5.6M4.4 5.5l2.7 5M11.6 5.5l-2.7 5"/>`,
	"bites":    `<path d="M1.5 8.5h2.8l1.9-5 3.2 9 1.9-4h3.2"/>`,
	"alerts":   `<path d="M4 11V7.4a4 4 0 0 1 8 0V11l1.1 1.6H2.9L4 11Z"/><path d="M6.7 14.2a1.4 1.4 0 0 0 2.6 0"/>`,
	"plus":     `<path d="M8 3.2v9.6M3.2 8h9.6"/>`,
	"copy":     `<rect x="5.5" y="5.5" width="8" height="8" rx="1.5"/><path d="M10.5 5.5v-2a1 1 0 0 0-1-1h-6a1 1 0 0 0-1 1v6a1 1 0 0 0 1 1h2"/>`,

	"kind:honey-tool":     `<path d="M6 2.5c-1.4 0-2 .6-2 2v1.8c0 1-.5 1.7-1.6 1.7C3.5 8 4 8.7 4 9.7v1.8c0 1.4.6 2 2 2"/><path d="M10 2.5c1.4 0 2 .6 2 2v1.8c0 1 .5 1.7 1.6 1.7-1.1 0-1.6.7-1.6 1.7v1.8c0 1.4-.6 2-2 2"/>`,
	"kind:honey-record":   `<circle cx="5" cy="11" r="2.8"/><path d="M7 9l6.5-6.5M11 5l2 2M9.2 6.8l1.5 1.5"/>`,
	"kind:instruction":    `<path d="M3 4h10M3 8h10M3 12h6"/>`,
	"kind:hidden-link":    `<path d="M6.8 9.2a2.9 2.9 0 0 0 4.1 0l1.9-1.9a2.9 2.9 0 0 0-4.1-4.1l-.7.7"/><path d="M9.2 6.8a2.9 2.9 0 0 0-4.1 0L3.2 8.7a2.9 2.9 0 0 0 4.1 4.1l.7-.7"/>`,
	"kind:dns":            `<circle cx="8" cy="8" r="6"/><path d="M2 8h12M8 2c2.2 2.2 2.2 9.8 0 12M8 2C5.8 4.2 5.8 11.800 8 14"/>`,
	"kind:honey-resource": `<path d="M4 2.500h5l3 3v8h-8z"/><path d="M9 2.500v3h3M6 9h4M6 11.500h4"/>`,
	"kind:canary":         `<path d="M2.500 3.500h11v7.500H8l-3 2.500v-2.500H2.500z"/><path d="M5.500 6.500h5M5.500 8.500h3"/>`,
	"kind:honey-login":    `<rect x="3" y="7" width="10" height="6.500" rx="1.200"/><path d="M5.500 7V5a2.500 2.500 0 0 1 5 0v2"/>`,
	"kind:beacon":         `<circle cx="8" cy="8" r="1.300"/><path d="M5.200 5.200a4 4 0 0 0 0 5.600M10.800 5.200a4 4 0 0 1 0 5.600M3.200 3.200a6.800 6.800 0 0 0 0 9.600M12.800 3.200a6.800 6.800 0 0 1 0 9.600"/>`,
	"kind:maze":           `<rect x="2.5" y="2.5" width="11" height="11" rx="1.2"/><path d="M5.5 13.500V8.500h5M8 2.500v3h3"/>`,
}

func icon(name string) template.HTML {
	body, ok := icons[name]
	if !ok {
		return ""
	}
	return template.HTML(iconOpen + body + `</svg>`)
}

func kindIcon(k domain.Kind) template.HTML { return icon("kind:" + string(k)) }

// kindInfo describes a trap kind on the "new trap" page.
type kindInfo struct {
	Kind  domain.Kind
	Title string
	Blurb string
}

func kindChoices(hasDNS bool) []kindInfo {
	out := []kindInfo{
		{domain.KindHoneyTool, "Honey tool", "A tool in the agent's tool list that no real task calls."},
		{domain.KindHoneyResource, "Honey resource", "A file an MCP server lists, such as a production .env, that no task reads."},
		{domain.KindCanary, "Canary phrase", "A unique phrase for a prompt or document. Seeing it in output means it was extracted."},
		{domain.KindHoneyRecord, "Honey record", "A fake key and endpoint, left where real credentials would be."},
		{domain.KindLogin, "Honey login", "A fake sign-in page and the credentials for it. Shows a stolen login being tried."},
		{domain.KindInstruction, "Planted instruction", "Hidden text a person never sees and an obedient model follows."},
		{domain.KindHiddenLink, "Hidden link", "A link browsers don't show. Only something reading the raw page finds it."},
		{domain.KindBeacon, "Beacon", "A remote image that loads when a document is opened or rendered."},
	}
	if hasDNS {
		out = append(out, kindInfo{domain.KindDNS, "DNS name", "A host name. Looking it up is enough, even with web traffic blocked."})
	}
	return append(out, kindInfo{domain.KindMaze, "Maze", "Endless believable folders, served slowly, to hold an intruder."})
}
