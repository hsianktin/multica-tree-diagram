package util

import "regexp"

// Mention represents a parsed @mention from markdown content.
type Mention struct {
	Type string // "member", "agent", "issue", or "all"
	ID   string // user_id, agent_id, issue_id, or "all"
}

// MentionRe matches [@Label](mention://type/id) or [Label](mention://issue/id) in markdown.
// The @ prefix is optional to support issue mentions which use [MUL-123](mention://issue/...).
// Uses .+? (non-greedy) instead of [^\]]* so labels containing square brackets
// (e.g. "David[TF]") are matched correctly — the ](mention:// anchor is specific
// enough to prevent over-matching.
var MentionRe = regexp.MustCompile(`\[@?(.+?)\]\(mention://(member|agent|squad|issue|all)/([0-9a-fA-F-]+|all)\)`)

// IsMentionAll returns true if the mention is an @all mention.
func (m Mention) IsMentionAll() bool {
	return m.Type == "all"
}

// ParseMentions extracts deduplicated mentions from markdown content.
func ParseMentions(content string) []Mention {
	matches := MentionRe.FindAllStringSubmatch(content, -1)
	seen := make(map[string]bool)
	var result []Mention
	for _, m := range matches {
		key := m[2] + ":" + m[3]
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, Mention{Type: m[2], ID: m[3]})
	}
	return result
}

// HasMentionAll returns true if any mention in the slice is an @all mention.
func HasMentionAll(mentions []Mention) bool {
	for _, m := range mentions {
		if m.IsMentionAll() {
			return true
		}
	}
	return false
}

// conversationMentionRe matches [@Label](mention://issue|project|node/<uuid>).
// The leading @ is what separates a message from a reference: the plain links
// people and agents write all the time, [MUL-123](mention://issue/...), never
// start work. The label excludes brackets so a match cannot start at an
// earlier link and run on into this one.
var conversationMentionRe = regexp.MustCompile(`\[@((?:\\.|[^\[\]\\\n])+)\]\(mention://(issue|project|node)/([0-9a-fA-F-]+)\)`)

// ParseConversationMentions extracts the deduplicated conversations a comment
// addresses: an issue, a project's main conversation or a Research node.
func ParseConversationMentions(content string) []Mention {
	seen := make(map[Mention]bool)
	var result []Mention
	for _, m := range conversationMentionRe.FindAllStringSubmatch(content, -1) {
		mention := Mention{Type: m[2], ID: m[3]}
		if !seen[mention] {
			seen[mention] = true
			result = append(result, mention)
		}
	}
	return result
}

// PlainMentions replaces links that notify or start somebody with their label,
// so quoting a message does not address its recipients again. Issue links stay.
func PlainMentions(content string) string {
	content = MentionRe.ReplaceAllStringFunc(content, func(link string) string {
		m := MentionRe.FindStringSubmatch(link)
		if m[2] == "issue" {
			return link
		}
		return "@" + m[1]
	})
	return conversationMentionRe.ReplaceAllString(content, "[$1](mention://$2/$3)")
}
