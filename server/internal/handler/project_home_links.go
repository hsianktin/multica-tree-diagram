package handler

import (
	"encoding/json"
	"strings"
)

// Caps on what a claim carries from a project's Home. The Home is edited by
// people and agents alike; a runaway layout must not turn every brief in the
// project into a link dump.
const (
	maxClaimHomeLinkSections = 8
	maxClaimHomeLinksPerSect = 20
)

// projectHomeLinksForClaim reads the link sections a project's Home shows from
// workspace.settings.project_home — the shared template's "links" sections the
// project does not hide, then the ones its override adds — the same selection
// `multica project home links` prints. Settings that are absent or unreadable
// yield no sections.
func projectHomeLinksForClaim(settings []byte, projectID string) []ProjectHomeLinkSection {
	if len(settings) == 0 || projectID == "" {
		return nil
	}
	var parsed struct {
		ProjectHome struct {
			Root struct {
				Sections []homeSection `json:"sections"`
			} `json:"root"`
			Projects map[string]struct {
				Hide []string      `json:"hide"`
				Add  []homeSection `json:"add"`
			} `json:"projects"`
		} `json:"project_home"`
	}
	if json.Unmarshal(settings, &parsed) != nil {
		return nil
	}
	override := parsed.ProjectHome.Projects[projectID]
	hidden := make(map[string]bool, len(override.Hide))
	for _, id := range override.Hide {
		hidden[id] = true
	}

	var out []ProjectHomeLinkSection
	collect := func(sections []homeSection, skipHidden bool) {
		for _, s := range sections {
			if s.Type != "links" || (skipHidden && hidden[s.id()]) {
				continue
			}
			if len(out) == maxClaimHomeLinkSections {
				return
			}
			section := ProjectHomeLinkSection{ID: s.id(), Title: strings.TrimSpace(s.Title)}
			for _, item := range s.Items {
				url := strings.TrimSpace(item.URL)
				if url == "" {
					continue
				}
				if len(section.Items) == maxClaimHomeLinksPerSect {
					break
				}
				section.Items = append(section.Items, ProjectHomeLink{
					Label: strings.TrimSpace(item.Label),
					URL:   url,
					Note:  strings.TrimSpace(item.Note),
				})
			}
			if len(section.Items) > 0 {
				out = append(out, section)
			}
		}
	}
	collect(parsed.ProjectHome.Root.Sections, true)
	collect(override.Add, false)
	return out
}

type homeSection struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
	Items []struct {
		Label string `json:"label"`
		URL   string `json:"url"`
		Note  string `json:"note"`
	} `json:"items"`
}

// id mirrors the web app: a section without an explicit id is addressed by
// its type.
func (s homeSection) id() string {
	if s.ID != "" {
		return s.ID
	}
	return s.Type
}
