package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Resource types beyond code: what a project's agents need to know about that
// is not a repository or a working directory.
//
//   - link: anything reachable by URL — docs, a dashboard, a design file, a
//     download shelf, a running service. kind is a free hint for the UI and
//     the brief ("docs", "dashboard", "service", …), not an enum.
//   - note: durable text the project wants every agent to read — a runbook,
//     a constraint, a glossary. Stored inline so it travels with the claim;
//     capped so one note cannot crowd the brief.
//   - host: a machine agents may use — an ssh alias or address, the
//     directory work lives in there, and what it is for. Never credentials:
//     the ref is shown in the UI and copied into every task's brief.

const (
	maxNoteResourceBytes = 16 * 1024
	maxResourceHintRunes = 500
)

type linkRef struct {
	URL  string `json:"url"`
	Kind string `json:"kind,omitempty"`
	Note string `json:"note,omitempty"`
}

func validateLinkRef(ref json.RawMessage) (json.RawMessage, error) {
	var payload linkRef
	if err := json.Unmarshal(ref, &payload); err != nil {
		return nil, fmt.Errorf("invalid link payload: %w", err)
	}
	payload.URL = strings.TrimSpace(payload.URL)
	if payload.URL == "" {
		return nil, errors.New("link: url is required")
	}
	u, err := url.Parse(payload.URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("link: url must be an absolute http(s) URL")
	}
	payload.Kind = strings.ToLower(strings.TrimSpace(payload.Kind))
	payload.Note = strings.TrimSpace(payload.Note)
	if err := checkHintLength("link", "kind", payload.Kind); err != nil {
		return nil, err
	}
	if err := checkHintLength("link", "note", payload.Note); err != nil {
		return nil, err
	}
	return json.Marshal(payload)
}

type noteRef struct {
	Text string `json:"text"`
}

func validateNoteRef(ref json.RawMessage) (json.RawMessage, error) {
	var payload noteRef
	if err := json.Unmarshal(ref, &payload); err != nil {
		return nil, fmt.Errorf("invalid note payload: %w", err)
	}
	payload.Text = strings.TrimSpace(payload.Text)
	if payload.Text == "" {
		return nil, errors.New("note: text is required")
	}
	if len(payload.Text) > maxNoteResourceBytes {
		return nil, fmt.Errorf("note: text is %d bytes, the limit is %d — link a document instead", len(payload.Text), maxNoteResourceBytes)
	}
	return json.Marshal(payload)
}

type hostRef struct {
	Host    string `json:"host"`
	User    string `json:"user,omitempty"`
	Workdir string `json:"workdir,omitempty"`
	Note    string `json:"note,omitempty"`
}

func validateHostRef(ref json.RawMessage) (json.RawMessage, error) {
	var payload hostRef
	if err := json.Unmarshal(ref, &payload); err != nil {
		return nil, fmt.Errorf("invalid host payload: %w", err)
	}
	payload.Host = strings.TrimSpace(payload.Host)
	payload.User = strings.TrimSpace(payload.User)
	payload.Workdir = strings.TrimSpace(payload.Workdir)
	payload.Note = strings.TrimSpace(payload.Note)
	if payload.Host == "" {
		return nil, errors.New("host: host is required (an ssh alias, hostname or address)")
	}
	if strings.ContainsAny(payload.Host, " \t\n/@") {
		return nil, errors.New("host: host must be a bare ssh alias, hostname or address (put the user in user)")
	}
	if strings.ContainsAny(payload.User, " \t\n@:") {
		return nil, errors.New("host: user must be a bare login name")
	}
	if payload.Workdir != "" && !isAbsoluteLocalPath(payload.Workdir) && !strings.HasPrefix(payload.Workdir, "~") {
		return nil, errors.New("host: workdir must be an absolute path or start with ~")
	}
	if err := checkHintLength("host", "note", payload.Note); err != nil {
		return nil, err
	}
	return json.Marshal(payload)
}

func checkHintLength(resourceType, field, value string) error {
	if utf8.RuneCountInString(value) > maxResourceHintRunes {
		return fmt.Errorf("%s: %s is longer than %d characters", resourceType, field, maxResourceHintRunes)
	}
	return nil
}
