package youtube

import "strings"

// syntheticContentHelp is the help page YouTube links from the "How this was made" section when the creator declares
// altered or synthetic content. The same section also announces automatic dubbing, with another help page, and its
// text follows the interface language, so the link is the only stable mark of the AI label.
const syntheticContentHelp = "/answer/15447836"

// aiLabeled reads the label from the description panel of a next answer.
func aiLabeled(next map[string]any) bool {
	for _, p := range List(next, "engagementPanels") {
		items := List(p, "engagementPanelSectionListRenderer", "content", "structuredDescriptionContentRenderer", "items")
		for _, it := range items {
			for _, run := range List(it, "howThisWasMadeSectionViewModel", "bodyText", "commandRuns") {
				if strings.Contains(Str(run, "onTap", "innertubeCommand", "urlEndpoint", "url"), syntheticContentHelp) {
					return true
				}
			}
		}
	}
	return false
}
