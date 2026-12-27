package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

// Task-shaped edits to a project's Home page, for agents keeping their own
// project's page current: the cover photo, link sections (downloads, docs),
// which sections show, and the brief. Each edit changes one project's
// override in workspace.settings.project_home and nothing else; the raw JSON
// stays available through `multica project template`.

var projectHomeCoverCmd = &cobra.Command{
	Use:   "cover <project>",
	Short: "Set the Home cover photo from a local image or URL, or clear it",
	Long: `Set the Home cover photo — the banner on the project's Home and its card in the
Projects gallery. A local file is uploaded to workspace storage, so the cover loads
wherever Multica is opened. Landscape, at least 1600px wide, reads best.

Credit the photo when its licence asks for it (most Creative Commons photos do):
  multica project home cover <project> --file cover.jpg \
    --credit "Ann Author · CC BY 4.0 · Wikimedia Commons" --source https://commons.wikimedia.org/...`,
	Args: exactArgs(1),
	RunE: runProjectHomeCover,
}

var projectHomeAssetCmd = &cobra.Command{
	Use:   "asset",
	Short: "Manage durable images used by a project's Home brief",
}

var projectHomeAssetUploadCmd = &cobra.Command{
	Use:   "upload <project>",
	Short: "Upload an image and print its durable workspace URL",
	Long: `Upload an image to workspace storage without changing the project's cover.
The returned /uploads URL is suitable for Markdown in the project's Home brief.`,
	Args: exactArgs(1),
	RunE: runProjectHomeAssetUpload,
}

var projectHomeLinksCmd = &cobra.Command{
	Use:   "links <project>",
	Short: "List the link sections (downloads, docs…) on a project's Home",
	Args:  exactArgs(1),
	RunE:  runProjectHomeLinks,
}

var projectHomeLinkCmd = &cobra.Command{
	Use:   "link",
	Short: "Add or remove a link in a section of a project's Home",
}

var projectHomeLinkAddCmd = &cobra.Command{
	Use:   "add <project>",
	Short: "Add a link to a section (created if missing); a link with the same URL or label is replaced",
	Long: `Add a link to a link section of the project's Home, e.g. a new installer:

  multica project home link add <project> --section downloads --title "Download" \
    --label "Windows installer" --note "Multica-Setup-0.1.6.exe" --url https://…/Multica-Setup-0.1.6.exe

The section is created when it does not exist yet (placed after --after, default at
the end). A link whose URL or label matches an existing one replaces it, so
re-running after a release updates the entry instead of duplicating it.`,
	Args: exactArgs(1),
	RunE: runProjectHomeLinkAdd,
}

var projectHomeLinkRemoveCmd = &cobra.Command{
	Use:   "remove <project>",
	Short: "Remove a link (by --url or --label), or a whole section with --all",
	Args:  exactArgs(1),
	RunE:  runProjectHomeLinkRemove,
}

var projectHomeSectionCmd = &cobra.Command{
	Use:   "section",
	Short: "Hide or show a section of a project's Home",
}

var projectHomeSectionHideCmd = &cobra.Command{
	Use:   "hide <project> <section-id>",
	Short: "Hide a section of the shared layout on this project's Home (e.g. rhythm, crew)",
	Args:  exactArgs(2),
	RunE:  func(cmd *cobra.Command, args []string) error { return runProjectHomeSection(cmd, args, true) },
}

var projectHomeSectionShowCmd = &cobra.Command{
	Use:   "show <project> <section-id>",
	Short: "Show a section this project's Home hides",
	Args:  exactArgs(2),
	RunE:  func(cmd *cobra.Command, args []string) error { return runProjectHomeSection(cmd, args, false) },
}

var projectHomeBriefCmd = &cobra.Command{
	Use:   "brief <project>",
	Short: "Replace the project's brief (its description), keeping sync markers",
	Long: `Replace the brief shown on the project's Home — the project description — from a
Markdown file or stdin. td sync markers already at the top of the description
(e.g. <!-- td:board=… -->, which the td bridge uses to map the project) are kept, so a
rewrite never unlinks the project. Other HTML comments belong to the brief and are
replaced with it.`,
	Args: exactArgs(1),
	RunE: runProjectHomeBrief,
}

func init() {
	projectHomeCmd.AddCommand(projectHomeCoverCmd, projectHomeAssetCmd, projectHomeLinksCmd, projectHomeLinkCmd, projectHomeSectionCmd, projectHomeBriefCmd)
	projectHomeAssetCmd.AddCommand(projectHomeAssetUploadCmd)
	projectHomeLinkCmd.AddCommand(projectHomeLinkAddCmd, projectHomeLinkRemoveCmd)
	projectHomeSectionCmd.AddCommand(projectHomeSectionHideCmd, projectHomeSectionShowCmd)

	projectHomeCoverCmd.Flags().String("file", "", "Local image to upload as the cover")
	projectHomeCoverCmd.Flags().String("url", "", "Image URL to use as the cover: a Multica /uploads path or an https URL")
	projectHomeCoverCmd.Flags().Bool("clear", false, "Remove the cover")
	projectHomeCoverCmd.Flags().String("credit", "", "Attribution shown on the cover, e.g. \"Author · CC BY 4.0 · Wikimedia Commons\"")
	projectHomeCoverCmd.Flags().String("source", "", "Where the photo came from; the credit links to it")
	projectHomeAssetUploadCmd.Flags().String("file", "", "Local image to upload (required)")
	projectHomeAssetUploadCmd.Flags().String("output", "json", "Output format: json")

	projectHomeLinksCmd.Flags().String("output", "table", "Output format: table or json")

	projectHomeLinkAddCmd.Flags().String("section", "links", "Section id, e.g. downloads, docs")
	projectHomeLinkAddCmd.Flags().String("title", "", "Section title shown on the page (set or changed with this)")
	projectHomeLinkAddCmd.Flags().String("after", "", "Place a new section after this section id (default: end)")
	projectHomeLinkAddCmd.Flags().String("label", "", "Link label (required)")
	projectHomeLinkAddCmd.Flags().String("url", "", "Link URL (required)")
	projectHomeLinkAddCmd.Flags().String("note", "", "Second line under the label: file name, size, platform")
	projectHomeLinkAddCmd.Flags().String("icon", "", "Glyph hint: download, link, book, terminal (default: guessed from the URL)")

	projectHomeLinkRemoveCmd.Flags().String("section", "links", "Section id")
	projectHomeLinkRemoveCmd.Flags().String("url", "", "Remove the link with this URL")
	projectHomeLinkRemoveCmd.Flags().String("label", "", "Remove the link with this label")
	projectHomeLinkRemoveCmd.Flags().Bool("all", false, "Remove the whole section")

	projectHomeBriefCmd.Flags().String("file", "", "Markdown file with the new brief (default: stdin)")
}

// ---------------------------------------------------------------------------
// One project's override, edited safely
// ---------------------------------------------------------------------------

// editProjectOverride applies edit to one project's override and saves it.
// Workspace settings are written whole, so two agents saving at once could
// drop each other's change; after saving, the override is read back and the
// edit re-applied on fresh data if someone else's write replaced it.
func editProjectOverride(ctx context.Context, client *cli.APIClient, projectID string, edit func(o map[string]any) error) (map[string]any, error) {
	for attempt := 0; attempt < 4; attempt++ {
		settings, home, err := loadProjectHomeSettings(ctx, client)
		if err != nil {
			return nil, err
		}
		projects := home["projects"].(map[string]any)
		override := map[string]any{}
		if o, ok := projects[projectID].(map[string]any); ok {
			override = deepCopy(o)
		}
		if err := edit(override); err != nil {
			return nil, err
		}
		if len(override) == 0 {
			delete(projects, projectID)
		} else {
			projects[projectID] = override
		}
		if err := saveProjectHome(ctx, client, settings, home); err != nil {
			return nil, err
		}
		_, fresh, err := loadProjectHomeSettings(ctx, client)
		if err != nil {
			return nil, err
		}
		got, _ := fresh["projects"].(map[string]any)[projectID].(map[string]any)
		if got == nil {
			got = map[string]any{}
		}
		if reflect.DeepEqual(normalizeJSON(got), normalizeJSON(override)) {
			return override, nil
		}
	}
	return nil, fmt.Errorf("another writer kept replacing the Home settings; try again")
}

// saveProjectHome writes the workspace settings back. A root that is still
// the built-in default is not stored, so later default changes reach it.
func saveProjectHome(ctx context.Context, client *cli.APIClient, settings, home map[string]any) error {
	if home["root_is_default"] == true {
		delete(home, "root")
	}
	delete(home, "root_is_default")
	settings[projectHomeSettingsKey] = home
	var updated map[string]any
	if err := client.PatchJSON(ctx, "/api/workspaces/"+client.WorkspaceID, map[string]any{"settings": settings}, &updated); err != nil {
		return fmt.Errorf("save Home settings: %w", err)
	}
	return nil
}

func deepCopy(m map[string]any) map[string]any {
	raw, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func normalizeJSON(m map[string]any) any {
	raw, _ := json.Marshal(m)
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}

func validLinkURL(u string) bool {
	if strings.HasPrefix(u, "/uploads/") {
		return true
	}
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Host != ""
}

var sectionIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// ---------------------------------------------------------------------------
// Pure edits (tested without a server)
// ---------------------------------------------------------------------------

// addSection is the override's list of sections it adds, as maps.
func addSections(o map[string]any) []any {
	list, _ := o["add"].([]any)
	return list
}

func findSection(o map[string]any, id string) (int, map[string]any) {
	for i, s := range addSections(o) {
		m, ok := s.(map[string]any)
		if ok && (m["id"] == id || (m["id"] == nil && m["type"] == id)) {
			return i, m
		}
	}
	return -1, nil
}

// upsertLink adds link to section id (creating a links section after `after`
// when missing). A link with the same url or label is replaced in place.
func upsertLink(o map[string]any, id, title, after string, link map[string]any) {
	_, section := findSection(o, id)
	if section == nil {
		section = map[string]any{"id": id, "type": "links", "items": []any{}}
		if after != "" {
			section["after"] = after
		}
		o["add"] = append(addSections(o), section)
	}
	if title != "" {
		section["title"] = title
	}
	items, _ := section["items"].([]any)
	for i, it := range items {
		m, ok := it.(map[string]any)
		if ok && (m["url"] == link["url"] || m["label"] == link["label"]) {
			items[i] = link
			section["items"] = items
			return
		}
	}
	section["items"] = append(items, link)
}

// removeLinks drops matching links (or the whole section) and reports how many went.
func removeLinks(o map[string]any, id, byURL, byLabel string, all bool) int {
	i, section := findSection(o, id)
	if section == nil {
		return 0
	}
	if all {
		list := addSections(o)
		o["add"] = append(list[:i:i], list[i+1:]...)
		if len(o["add"].([]any)) == 0 {
			delete(o, "add")
		}
		return 1
	}
	items, _ := section["items"].([]any)
	kept := []any{}
	removed := 0
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m != nil && ((byURL != "" && m["url"] == byURL) || (byLabel != "" && m["label"] == byLabel)) {
			removed++
			continue
		}
		kept = append(kept, it)
	}
	section["items"] = kept
	return removed
}

// setHidden adds or removes id from the override's hide list.
func setHidden(o map[string]any, id string, hidden bool) {
	list, _ := o["hide"].([]any)
	out := []any{}
	for _, h := range list {
		if h != id {
			out = append(out, h)
		}
	}
	if hidden {
		out = append(out, id)
	}
	if len(out) == 0 {
		delete(o, "hide")
	} else {
		o["hide"] = out
	}
}

var leadingMarkers = regexp.MustCompile(`^(\s*<!--[\s\S]*?-->\s*)+`)
var tdSyncMarker = regexp.MustCompile(`(?m)^[ \t]*(<!--[ \t]*td:[a-zA-Z0-9_-]+(?:[ \t]*=[^\r\n]*?)?[ \t]*-->)[ \t]*$`)

// mergeBrief keeps td sync markers at the top of the current description in
// front of the new brief. Other leading comments are brief content: preserving
// them would promote generated render markers on every rewrite and duplicate
// them indefinitely.
func mergeBrief(current, next string) string {
	next = strings.TrimSpace(next)
	leading := leadingMarkers.FindString(current)
	matches := tdSyncMarker.FindAllStringSubmatch(leading, -1)
	missing := make([]string, 0, len(matches))
	seen := map[string]bool{}
	for _, match := range matches {
		marker := strings.TrimSpace(match[1])
		if seen[marker] || strings.Contains(next, marker) {
			continue
		}
		seen[marker] = true
		missing = append(missing, marker)
	}
	if len(missing) == 0 {
		return next
	}
	return strings.Join(missing, "\n") + "\n\n" + next
}

// ---------------------------------------------------------------------------
// Commands
// ---------------------------------------------------------------------------

func homeClient(cmd *cobra.Command, ref string) (*cli.APIClient, context.Context, context.CancelFunc, string, error) {
	client, err := newAPIClient(cmd)
	if err != nil {
		return nil, nil, nil, "", err
	}
	ctx, cancel := cli.APIContext(context.Background())
	project, err := resolveProjectID(ctx, client, ref)
	if err != nil {
		cancel()
		return nil, nil, nil, "", fmt.Errorf("resolve project: %w", err)
	}
	return client, ctx, cancel, project.ID, nil
}

type projectCoverUploader interface {
	UploadFileWithURL(context.Context, []byte, string) (string, string, error)
}

func uploadProjectCover(ctx context.Context, uploader projectCoverUploader, data []byte, filename string) (string, error) {
	_, uploadedURL, err := uploader.UploadFileWithURL(ctx, data, filename)
	if err != nil {
		return "", err
	}
	cover, ok := normalizeCoverURL(uploadedURL)
	if !ok {
		return "", fmt.Errorf("upload returned %q, not an image URL", uploadedURL)
	}
	return cover, nil
}

func runProjectHomeAssetUpload(cmd *cobra.Command, args []string) error {
	file, _ := cmd.Flags().GetString("file")
	if strings.TrimSpace(file) == "" {
		return fmt.Errorf("--file is required")
	}
	client, ctx, cancel, projectID, err := homeClient(cmd, args[0])
	if err != nil {
		return err
	}
	defer cancel()
	data, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("read image: %w", err)
	}
	url, err := uploadProjectCover(ctx, client, data, filepath.Base(file))
	if err != nil {
		return fmt.Errorf("upload project Home asset: %w", err)
	}
	return cli.PrintJSON(os.Stdout, map[string]string{"project_id": projectID, "url": url})
}

// normalizeCoverURL turns a cover value into one every browser can load, or
// reports false. The web app's CSP allows images from its own origin, https:
// and data:, so a cover must be a relative /uploads path (served by whichever
// address Multica is opened at), an https URL, or a data:image URI. An
// absolute URL to a Multica /uploads path, such as http://<lan-ip>:8090/uploads/…,
// is reduced to that path: it is the same file without the host that only
// loads from one address. A bare attachment ID is not a URL and is refused.
func normalizeCoverURL(u string) (string, bool) {
	u = strings.TrimSpace(u)
	switch {
	case strings.HasPrefix(u, "/uploads/"):
		return u, true
	case strings.HasPrefix(u, "data:image/"):
		return u, true
	}
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || (p.Scheme != "http" && p.Scheme != "https") {
		return "", false
	}
	if strings.HasPrefix(p.Path, "/uploads/") {
		return p.Path, true
	}
	if p.Scheme != "https" {
		return "", false
	}
	return u, true
}

func runProjectHomeCover(cmd *cobra.Command, args []string) error {
	file, _ := cmd.Flags().GetString("file")
	link, _ := cmd.Flags().GetString("url")
	clear, _ := cmd.Flags().GetBool("clear")
	credit, _ := cmd.Flags().GetString("credit")
	source, _ := cmd.Flags().GetString("source")
	chosen := 0
	for _, set := range []bool{file != "", link != "", clear} {
		if set {
			chosen++
		}
	}
	if chosen != 1 {
		return fmt.Errorf("give exactly one of --file, --url or --clear")
	}
	if link != "" {
		normalized, ok := normalizeCoverURL(link)
		if !ok {
			return fmt.Errorf("--url must be a Multica /uploads path, an https URL or a data:image URI (plain http is blocked by the web app's CSP); to use a local image pass --file")
		}
		link = normalized
	}
	if source != "" && !validLinkURL(source) {
		return fmt.Errorf("--source must be an http(s) URL")
	}

	client, ctx, cancel, projectID, err := homeClient(cmd, args[0])
	if err != nil {
		return err
	}
	defer cancel()

	cover := link
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read cover: %w", err)
		}
		if kind := http.DetectContentType(data); !strings.HasPrefix(kind, "image/") {
			return fmt.Errorf("%s is %s, not an image", filepath.Base(file), kind)
		}
		uploaded, err := uploadProjectCover(ctx, client, data, file)
		if err != nil {
			return fmt.Errorf("upload cover: %w", err)
		}
		cover = uploaded
	}

	_, err = editProjectOverride(ctx, client, projectID, func(o map[string]any) error {
		delete(o, "cover")
		delete(o, "cover_credit")
		delete(o, "cover_source")
		if clear {
			return nil
		}
		o["cover"] = cover
		if credit != "" {
			o["cover_credit"] = credit
		}
		if source != "" {
			o["cover_source"] = source
		}
		return nil
	})
	if err != nil {
		return err
	}
	if clear {
		fmt.Fprintln(os.Stderr, "Cover removed.")
	} else {
		fmt.Fprintln(os.Stderr, "Cover set: "+cover)
	}
	return nil
}

func runProjectHomeLinks(cmd *cobra.Command, args []string) error {
	client, ctx, cancel, projectID, err := homeClient(cmd, args[0])
	if err != nil {
		return err
	}
	defer cancel()
	_, home, err := loadProjectHomeSettings(ctx, client)
	if err != nil {
		return err
	}
	sections := projectHomeLinkSections(home, projectID)
	if output, _ := cmd.Flags().GetString("output"); output == "json" {
		if sections == nil {
			sections = []map[string]any{}
		}
		return cli.PrintJSON(os.Stdout, sections)
	}
	rows := [][]string{}
	for _, s := range sections {
		id := strVal(s, "id")
		if id == "" {
			id = strVal(s, "type")
		}
		items, _ := s["items"].([]any)
		for _, it := range items {
			m, _ := it.(map[string]any)
			if m == nil {
				continue
			}
			rows = append(rows, []string{id, strVal(s, "title"), strVal(m, "label"), strVal(m, "url"), strVal(m, "note")})
		}
	}
	cli.PrintTable(os.Stdout, []string{"SECTION", "TITLE", "LABEL", "URL", "NOTE"}, rows)
	return nil
}

func runProjectHomeLinkAdd(cmd *cobra.Command, args []string) error {
	section, _ := cmd.Flags().GetString("section")
	title, _ := cmd.Flags().GetString("title")
	after, _ := cmd.Flags().GetString("after")
	label, _ := cmd.Flags().GetString("label")
	link, _ := cmd.Flags().GetString("url")
	note, _ := cmd.Flags().GetString("note")
	icon, _ := cmd.Flags().GetString("icon")
	if !sectionIDPattern.MatchString(section) {
		return fmt.Errorf("--section must be a short lowercase id like downloads or docs")
	}
	if strings.TrimSpace(label) == "" || !validLinkURL(link) {
		return fmt.Errorf("--label and an http(s) --url are required")
	}
	item := map[string]any{"label": strings.TrimSpace(label), "url": link}
	if note != "" {
		item["note"] = note
	}
	if icon != "" {
		item["icon"] = icon
	}

	client, ctx, cancel, projectID, err := homeClient(cmd, args[0])
	if err != nil {
		return err
	}
	defer cancel()
	_, err = editProjectOverride(ctx, client, projectID, func(o map[string]any) error {
		upsertLink(o, section, title, after, item)
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Saved %q in section %s.\n", item["label"], section)
	return nil
}

func runProjectHomeLinkRemove(cmd *cobra.Command, args []string) error {
	section, _ := cmd.Flags().GetString("section")
	byURL, _ := cmd.Flags().GetString("url")
	byLabel, _ := cmd.Flags().GetString("label")
	all, _ := cmd.Flags().GetBool("all")
	if !all && byURL == "" && byLabel == "" {
		return fmt.Errorf("give --url, --label or --all")
	}
	client, ctx, cancel, projectID, err := homeClient(cmd, args[0])
	if err != nil {
		return err
	}
	defer cancel()
	removed := 0
	_, err = editProjectOverride(ctx, client, projectID, func(o map[string]any) error {
		removed = removeLinks(o, section, byURL, byLabel, all)
		return nil
	})
	if err != nil {
		return err
	}
	if removed == 0 {
		return fmt.Errorf("nothing matched in section %s (shared-layout sections are edited with `multica project template`)", section)
	}
	fmt.Fprintf(os.Stderr, "Removed %d from section %s.\n", removed, section)
	return nil
}

func runProjectHomeSection(cmd *cobra.Command, args []string, hidden bool) error {
	id := args[1]
	if !sectionIDPattern.MatchString(id) {
		return fmt.Errorf("section id must be a short lowercase id (see `multica project template get`)")
	}
	client, ctx, cancel, projectID, err := homeClient(cmd, args[0])
	if err != nil {
		return err
	}
	defer cancel()
	_, err = editProjectOverride(ctx, client, projectID, func(o map[string]any) error {
		setHidden(o, id, hidden)
		return nil
	})
	if err != nil {
		return err
	}
	state := "shown"
	if hidden {
		state = "hidden"
	}
	fmt.Fprintf(os.Stderr, "Section %s %s.\n", id, state)
	return nil
}

func runProjectHomeBrief(cmd *cobra.Command, args []string) error {
	var raw []byte
	var err error
	if path, _ := cmd.Flags().GetString("file"); path != "" {
		raw, err = os.ReadFile(path)
	} else {
		raw, err = io.ReadAll(os.Stdin)
	}
	if err != nil {
		return fmt.Errorf("read brief: %w", err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		return fmt.Errorf("the brief is empty")
	}
	client, ctx, cancel, projectID, err := homeClient(cmd, args[0])
	if err != nil {
		return err
	}
	defer cancel()
	var project map[string]any
	if err := client.GetJSON(ctx, "/api/projects/"+projectID, &project); err != nil {
		return fmt.Errorf("get project: %w", err)
	}
	description := mergeBrief(strVal(project, "description"), string(raw))
	var result map[string]any
	if err := client.PutJSON(ctx, "/api/projects/"+projectID, map[string]any{"description": description}, &result); err != nil {
		return fmt.Errorf("update brief: %w", err)
	}
	fmt.Fprintln(os.Stderr, "Brief updated.")
	return nil
}
