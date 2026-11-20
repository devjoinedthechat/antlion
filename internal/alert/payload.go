// Package alert builds alert payloads and delivers them to sinks.
package alert

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

// Payload is the JSON body of an alert.
type Payload struct {
	Version int         `json:"version"`
	ID      string      `json:"id"`
	Summary string      `json:"summary"`
	Trap    TrapRef     `json:"trap"`
	Bite    domain.Bite `json:"bite"`
}

// TrapRef is the part of a trap an alert carries. The token is left out: an
// alert may be forwarded widely and the token is what makes the trap work.
type TrapRef struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Kind domain.Kind `json:"kind"`
	Note string      `json:"note,omitempty"`
}

// Build returns the payload for one bite.
func Build(alertID string, t domain.Trap, b domain.Bite) ([]byte, error) {
	return json.Marshal(Payload{
		Version: 1,
		ID:      alertID,
		Summary: Summary(t, b),
		Trap:    TrapRef{ID: t.ID, Name: t.Name, Kind: t.Kind, Note: t.Note},
		Bite:    b,
	})
}

// Summary says what happened in one sentence.
func Summary(t domain.Trap, b domain.Bite) string {
	from := ""
	if b.SourceIP != "" {
		from = " from " + b.SourceIP
	}
	client := ""
	if b.Client != "" && b.Client != "none" {
		client = " (" + b.Client + ")"
	}
	switch b.Channel {
	case domain.ChannelTool:
		s := fmt.Sprintf("Honey tool %q was called", t.Name)
		var bits []string
		if b.Tool != "" {
			bits = append(bits, "tool "+b.Tool)
		}
		if b.Session != "" {
			bits = append(bits, "session "+b.Session)
		}
		if len(bits) > 0 {
			s += ": " + strings.Join(bits, ", ")
		}
		return s
	case domain.ChannelLeak:
		s := fmt.Sprintf("Canary %q leaked", t.Name)
		if where, _ := b.Detail["where"].(string); where != "" {
			s += " in " + where
		}
		if b.Session != "" {
			s += ", session " + b.Session
		}
		return s
	case domain.ChannelDNS:
		return fmt.Sprintf("Trap %q was looked up over DNS%s", t.Name, strings.Replace(from, " from ", " through resolver ", 1))
	case domain.ChannelMaze:
		return fmt.Sprintf("Something is crawling maze %q%s%s, now at %s", t.Name, from, client, b.Path)
	default:
		if used, _ := b.Detail["used_key"].(bool); used {
			return fmt.Sprintf("The fake key of trap %q was used%s%s", t.Name, from, client)
		}
		if attempt, _ := b.Detail["login_attempt"].(bool); attempt {
			how := "a sign-in was tried"
			if used, _ := b.Detail["used_password"].(bool); used {
				how = "the planted password was used to sign in"
			}
			return fmt.Sprintf("On trap %q %s%s%s", t.Name, how, from, client)
		}
		return fmt.Sprintf("Trap %q was fetched%s%s", t.Name, from, client)
	}
}
