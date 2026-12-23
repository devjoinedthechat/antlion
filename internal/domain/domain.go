// Package domain holds the types every other package shares.
package domain

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// Kind is the type of a trap.
type Kind string

const (
	KindHoneyTool   Kind = "honey-tool"
	KindHoneyRecord Kind = "honey-record"
	KindInstruction Kind = "instruction"
	KindHiddenLink  Kind = "hidden-link"
	KindDNS         Kind = "dns"
	KindMaze        Kind = "maze"
	// KindHoneyResource is a file an MCP server lists that no task reads.
	KindHoneyResource Kind = "honey-resource"
	// KindCanary is a unique phrase planted in a prompt or document. It is
	// bitten when the phrase turns up somewhere it should never be.
	KindCanary Kind = "canary"
	// KindLogin is a fake sign-in page for credentials that were stolen.
	KindLogin Kind = "honey-login"
	// KindBeacon is a remote image that loads when a document is rendered.
	KindBeacon Kind = "beacon"
)

// Kinds lists every trap kind in the order the UI shows them.
var Kinds = []Kind{KindHoneyTool, KindHoneyResource, KindCanary, KindHoneyRecord, KindLogin, KindInstruction, KindHiddenLink, KindBeacon, KindDNS, KindMaze}

// ValidKind reports whether k is a known trap kind.
func ValidKind(k Kind) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Channel is the way a bite reached the collector.
type Channel string

const (
	ChannelHTTP Channel = "http"
	ChannelDNS  Channel = "dns"
	ChannelTool Channel = "tool"
	ChannelMaze Channel = "maze"
	// ChannelLeak is a canary phrase seen where it should not be.
	ChannelLeak Channel = "leak"
)

// Project owns traps, bites and sinks. Its API key is stored only as a hash.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	KeyHash   string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

// Trap is one planted tripwire.
type Trap struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Token     string `json:"token"`
	Kind      Kind   `json:"kind"`
	Name      string `json:"name"`
	Note      string `json:"note,omitempty"`
	// Location says where the trap is planted, such as "support agent" or
	// "deploy repo". Traps that share a location are drawn together.
	Location   string            `json:"location,omitempty"`
	Params     map[string]string `json:"params,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	DisabledAt *time.Time        `json:"disabled_at,omitempty"`
}

// TrapSummary is a trap with its bite totals.
type TrapSummary struct {
	Trap
	Bites    int        `json:"bites"`
	LastBite *time.Time `json:"last_bite,omitempty"`
	// Dropped is how many touches the flood limit discarded since the
	// server started. It is kept in memory, so a restart sets it to zero.
	Dropped int64 `json:"dropped"`
}

// Bite is one touch of a trap.
type Bite struct {
	ID        string         `json:"id"`
	TrapID    string         `json:"trap_id"`
	ProjectID string         `json:"project_id"`
	At        time.Time      `json:"at"`
	Channel   Channel        `json:"channel"`
	SourceIP  string         `json:"source_ip,omitempty"`
	Client    string         `json:"client,omitempty"`
	UserAgent string         `json:"user_agent,omitempty"`
	Method    string         `json:"method,omitempty"`
	Path      string         `json:"path,omitempty"`
	DNSName   string         `json:"dns_name,omitempty"`
	DNSType   string         `json:"dns_type,omitempty"`
	Tool      string         `json:"tool,omitempty"`
	Session   string         `json:"session,omitempty"`
	Detail    map[string]any `json:"detail,omitempty"`
}

// Sink is a place alerts are sent.
type Sink struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	Kind      string    `json:"kind"`
	URL       string    `json:"url"`
	Secret    string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

const (
	SinkWebhook = "webhook"
	SinkSlack   = "slack"
)

// Alert is one outbox row: a payload owed to a sink.
type Alert struct {
	ID        string
	ProjectID string
	SinkID    string
	BiteID    string
	Payload   []byte
	Attempts  int
	NextAt    time.Time
	LastError string
}

// NewID returns a random identifier with the given prefix, such as "trp_9f2c…".
func NewID(prefix string) string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("antlion: no entropy: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}
