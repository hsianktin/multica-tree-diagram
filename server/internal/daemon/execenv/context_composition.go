package execenv

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// ContextCompositionManifestRelPath is deliberately outside provider-owned
	// config. It is an inventory, not another instruction channel.
	ContextCompositionManifestRelPath = ".agent_context/composition.json"
	contextCompositionManagedBy       = "multica-context-composition"

	// maxContextLayerBytes is a last-resort guard above the server-side field
	// limits. Keeping it here prevents a malformed/legacy claim from turning one
	// owner-scoped source into an unbounded provider prompt while leaving normal
	// existing agents byte-for-byte unchanged.
	maxContextLayerBytes = 256 * 1024
)

type ContextLayerKind string

const (
	layerRuntimeContract ContextLayerKind = "runtime_contract"
	layerProviderAdapter ContextLayerKind = "provider_adapter"
	layerAgentIdentity   ContextLayerKind = "agent_identity"
	layerWorkspacePolicy ContextLayerKind = "workspace_policy"
	layerProjectPolicy   ContextLayerKind = "project_policy"
	layerCapabilities    ContextLayerKind = "capabilities"
)

// ContextLayer is one owner-scoped input to the provider context. Body stays
// process-local; diagnostics expose only the metadata derived from it.
type ContextLayer struct {
	Kind       ContextLayerKind
	SourceID   string
	OwnerScope string
	Precedence int
	Delivery   string
	Body       string
	Redacted   bool
	fileOnly   bool
}

type ContextManifestEntry struct {
	Kind        ContextLayerKind `json:"kind"`
	SourceID    string           `json:"source_id"`
	OwnerScope  string           `json:"owner_scope"`
	Precedence  int              `json:"precedence"`
	Delivery    string           `json:"delivery"`
	RenderOrder int              `json:"render_order"`
	ByteCount   int              `json:"byte_count"`
	SHA256      string           `json:"sha256"`
	Redacted    bool             `json:"redacted"`
}

type ContextCapabilityManifest struct {
	Skills        []string `json:"skills,omitempty"`
	MCPServers    []string `json:"mcp_servers,omitempty"`
	SessionResume bool     `json:"session_resume"`
}

type ContextCompositionManifest struct {
	ManagedBy    string                    `json:"managed_by"`
	Version      int                       `json:"version"`
	Provider     string                    `json:"provider"`
	Layers       []ContextManifestEntry    `json:"layers"`
	Capabilities ContextCapabilityManifest `json:"capabilities"`
	TotalBytes   int                       `json:"total_bytes"`
}

// ContextComposition preserves the established provider render order while
// making ownership and precedence explicit. Transport separation can now move
// one layer at a time without re-parsing a monolithic markdown blob.
type ContextComposition struct {
	Provider     string
	Layers       []ContextLayer
	Capabilities ContextCapabilityManifest
}

func (c ContextComposition) Render() string { return c.render(false) }

func (c ContextComposition) render(inline bool) string {
	var b strings.Builder
	for _, layer := range c.Layers {
		if inline && layer.fileOnly {
			continue
		}
		b.WriteString(layer.Body)
	}
	return b.String()
}

func (c ContextComposition) Manifest() ContextCompositionManifest {
	manifest := ContextCompositionManifest{
		ManagedBy:    contextCompositionManagedBy,
		Version:      1,
		Provider:     c.Provider,
		Capabilities: c.Capabilities,
		Layers:       make([]ContextManifestEntry, 0, len(c.Layers)),
	}
	for i, layer := range c.Layers {
		digest := sha256.Sum256([]byte(layer.Body))
		manifest.Layers = append(manifest.Layers, ContextManifestEntry{
			Kind:        layer.Kind,
			SourceID:    layer.SourceID,
			OwnerScope:  layer.OwnerScope,
			Precedence:  layer.Precedence,
			Delivery:    layer.Delivery,
			RenderOrder: i,
			ByteCount:   len(layer.Body),
			SHA256:      hex.EncodeToString(digest[:]),
			Redacted:    layer.Redacted,
		})
		manifest.TotalBytes += len(layer.Body)
	}
	return manifest
}

func (c ContextComposition) ManifestJSON() ([]byte, error) {
	return json.MarshalIndent(c.Manifest(), "", "  ")
}

type contextComposer struct {
	provider string
	inline   bool
	layers   []ContextLayer
	seen     map[string]struct{}
}

func newContextComposer(provider string, inline ...bool) *contextComposer {
	deliversInline := len(inline) > 0 && inline[0]
	return &contextComposer{provider: provider, inline: deliversInline, seen: make(map[string]struct{})}
}

func (c *contextComposer) add(kind ContextLayerKind, sourceID, ownerScope string, precedence int, redacted bool, render func(*strings.Builder)) {
	var b strings.Builder
	if render != nil {
		render(&b)
	}
	body := strings.ReplaceAll(b.String(), "\r\n", "\n")
	if len(body) > maxContextLayerBytes {
		body = truncateUTF8(body, maxContextLayerBytes-len("\n\n[Multica: layer truncated at size limit]\n")) + "\n\n[Multica: layer truncated at size limit]\n"
	}
	digest := sha256.Sum256([]byte(body))
	key := fmt.Sprintf("%s\x00%s\x00%x", kind, sourceID, digest)
	if _, duplicate := c.seen[key]; duplicate {
		return
	}
	c.seen[key] = struct{}{}
	c.layers = append(c.layers, ContextLayer{
		Kind:       kind,
		SourceID:   sourceID,
		OwnerScope: ownerScope,
		Precedence: precedence,
		Delivery:   providerContextDelivery(c.provider, c.inline),
		Body:       body,
		Redacted:   redacted,
	})
}

func providerContextDelivery(provider string, inline bool) string {
	path := runtimeConfigPath("", provider)
	if path == "" {
		return "prompt_only"
	}
	delivery := "native_file:" + filepath.Base(path)
	if inline {
		delivery += "+inline_system_prompt"
	}
	return delivery
}

func composeRuntimeContext(provider string, ctx TaskContextForEnv) ContextComposition {
	c := newContextComposer(provider, ctx.ProviderInlineBrief)
	kind := classifyTask(ctx)
	agentSource := "agent:unbound"
	if ctx.AgentID != "" {
		agentSource = "agent:" + ctx.AgentID
	}

	// Metadata-only adapter entry. Its empty body changes no provider prompt,
	// but makes the selected adapter and delivery path inspectable.
	c.add(layerProviderAdapter, "provider:"+provider, "provider", 30, false, nil)
	c.add(layerRuntimeContract, "runtime:header", "platform", 20, false, writeHeader)
	if ctx.IsProjectManager && ProjectManagerSystemPrompt(provider, true) == "" {
		c.add(layerRuntimeContract, "runtime:project-manager-policy", "platform", 20, false, func(b *strings.Builder) {
			b.WriteString(projectManagerPolicy + "\n\n")
		})
		layer := &c.layers[len(c.layers)-1]
		layer.Delivery = providerContextDelivery(provider, false)
		layer.fileOnly = true // Never serialize the policy into a provider's user-message fallback.
	}
	c.add(layerRuntimeContract, "runtime:background-safety", "platform", 20, false, writeBackgroundTaskSafetySlim)
	c.add(layerAgentIdentity, agentSource+":identity", "agent", 40, true, func(b *strings.Builder) { writeAgentIdentity(b, ctx) })
	c.add(layerWorkspacePolicy, "workspace:requesting-user", "workspace", 50, true, func(b *strings.Builder) { writeRequestingUser(b, ctx) })
	c.add(layerWorkspacePolicy, "workspace:policy", "workspace", 50, true, func(b *strings.Builder) { writeWorkspaceContext(b, ctx) })

	if kind == kindPropositionNode {
		c.add(layerRuntimeContract, "runtime:commands-proposition-node", "platform", 20, false, writeAvailableCommandsPropositionNode)
	} else if kind == kindQuickCreate {
		c.add(layerRuntimeContract, "runtime:commands-quick-create", "platform", 20, false, writeAvailableCommandsQuickCreate)
	} else {
		c.add(layerRuntimeContract, "runtime:commands", "platform", 20, false, func(b *strings.Builder) { writeAvailableCommands(b, ctx) })
	}
	c.add(layerRuntimeContract, "runtime:issue-body-format", "platform", 20, false, writeIssueBodyFormatting)
	if kind == kindIssue {
		c.add(layerRuntimeContract, "runtime:comment-format", "platform", 20, false, writeCommentFormatting)
	}
	if kind != kindQuickCreate {
		c.add(layerProjectPolicy, "workspace:repositories", "workspace", 50, true, func(b *strings.Builder) { writeRepositories(b, ctx) })
	}
	c.add(layerProjectPolicy, "project:"+stableSourceID(ctx.ProjectID)+":facts", "project", 60, true, func(b *strings.Builder) { writeProjectContext(b, ctx) })
	if kind.hasIssueContext() {
		c.add(layerRuntimeContract, "runtime:issue-metadata", "platform", 20, false, writeIssueMetadata)
	}
	if kind == kindIssue {
		c.add(layerRuntimeContract, "runtime:instruction-precedence", "platform", 20, false, writeInstructionPrecedence)
	}
	c.add(layerRuntimeContract, "runtime:workflow-header", "platform", 20, false, writeWorkflowHeader)
	switch kind {
	case kindPropositionNode:
		c.add(layerRuntimeContract, "runtime:workflow-proposition-node", "platform", 20, false, func(b *strings.Builder) { writeWorkflowPropositionNode(b, ctx) })
	case kindChat:
		c.add(layerRuntimeContract, "runtime:workflow-chat", "platform", 20, false, writeWorkflowChat)
	case kindQuickCreate:
		c.add(layerRuntimeContract, "runtime:workflow-quick-create", "platform", 20, false, writeWorkflowQuickCreate)
	case kindAutopilotRunOnly:
		c.add(layerRuntimeContract, "runtime:workflow-autopilot", "platform", 20, false, func(b *strings.Builder) { writeWorkflowAutopilot(b, ctx) })
	case kindIssue:
		c.add(layerRuntimeContract, "runtime:workflow-issue", "platform", 20, false, func(b *strings.Builder) { writeWorkflowIssue(b, ctx) })
	}
	if kind.hasIssueContext() && ctx.IssueID != "" && ctx.ProjectMode != "research" {
		c.add(layerRuntimeContract, "runtime:sub-issues", "platform", 20, false, writeSubIssueCreation)
	}
	c.add(layerCapabilities, agentSource+":skills", "agent", 40, false, func(b *strings.Builder) { writeSkills(b, ctx) })
	if kind == kindIssue {
		c.add(layerRuntimeContract, "runtime:mentions", "platform", 20, false, writeMentions)
		c.add(layerRuntimeContract, "runtime:attachments", "platform", 20, false, writeAttachments)
	}
	c.add(layerRuntimeContract, "runtime:cli-only", "platform", 20, false, func(b *strings.Builder) { writeAlwaysUseCLI(b, kind) })
	c.add(layerRuntimeContract, "runtime:output", "platform", 20, false, func(b *strings.Builder) { writeOutput(b, kind, ctx) })

	visibleSkills := modelVisibleSkills(ctx.AgentSkills)
	skills := make([]string, 0, len(visibleSkills))
	for _, skill := range visibleSkills {
		skills = append(skills, skill.Name)
	}
	mcpServers := append([]string(nil), ctx.MCPServerNames...)
	sort.Strings(mcpServers)
	mcpServers = compactStrings(mcpServers)
	return ContextComposition{
		Provider: provider,
		Layers:   c.layers,
		Capabilities: ContextCapabilityManifest{
			Skills:        skills,
			MCPServers:    mcpServers,
			SessionResume: ctx.PriorSessionResumed,
		},
	}
}

func stableSourceID(id string) string {
	if strings.TrimSpace(id) == "" {
		return "none"
	}
	return id
}

func compactStrings(values []string) []string {
	out := values[:0]
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || (len(out) > 0 && out[len(out)-1] == value) {
			continue
		}
		out = append(out, value)
	}
	return out
}
