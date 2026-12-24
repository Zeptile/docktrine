package changelog

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// Discord refuses an embed with a longer description
const discordLimit = 4096

// brass, as in the web UI
const discordColor = 0xB08D3C

// DiscordMessage is what a Discord webhook takes.
type DiscordMessage struct {
	Embeds []DiscordEmbed `json:"embeds"`
	// Empty, so nothing in the notes can ping anyone
	AllowedMentions struct {
		Parse []string `json:"parse"`
	} `json:"allowed_mentions"`
}

// DiscordEmbed is the box the notes are in.
type DiscordEmbed struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Color       int    `json:"color"`
}

// Discord is the message announcing the release, whose page is at url.
func (r Release) Discord(url string) DiscordMessage {
	m := DiscordMessage{Embeds: []DiscordEmbed{{
		Title: r.Name(), URL: url, Description: r.fit(url, discordLimit), Color: discordColor,
	}}}
	m.AllowedMentions.Parse = []string{}
	return m
}

// fit is the notes in at most limit characters. When they're too long, whole
// items go, the last ones first and the upgrade notes only once nothing else
// is left, and a link says how many.
func (r Release) fit(url string, limit int) string {
	sections := make([]Section, len(r.Sections))
	copy(sections, r.Sections)
	for left := 0; ; left++ {
		var b strings.Builder
		for _, s := range sections {
			if len(s.Items) == 0 {
				continue
			}
			fmt.Fprintf(&b, "**%s**\n", s.Title)
			for _, item := range s.Items {
				fmt.Fprintf(&b, "- %s\n", item)
			}
			b.WriteString("\n")
		}
		if left > 0 {
			fmt.Fprintf(&b, "[%d more in the full notes](%s)", left, url)
		}
		text := strings.TrimSpace(b.String())
		if len(utf16.Encode([]rune(text))) <= limit || !dropLast(sections) {
			return text
		}
	}
}

// dropLast takes out the last item, sparing the upgrade notes
func dropLast(sections []Section) bool {
	for _, upgrade := range []bool{false, true} {
		for i := len(sections) - 1; i >= 0; i-- {
			s := &sections[i]
			if n := len(s.Items); n > 0 && (s.Title == UpgradeNotes) == upgrade {
				s.Items = s.Items[:n-1]
				return true
			}
		}
	}
	return false
}
