package nerdfont

import (
	"testing"

	"jumpkick.build/jk/internal/cli/output"
)

func TestFontCaps(t *testing.T) {
	cases := []struct {
		caps  output.NerdCaps
		fonts []string
	}{
		{output.NerdAll, []string{
			// Nerd Fonts grant both axes.
			"JetBrainsMono Nerd Font", "JetBrainsMono Nerd Font Mono", "Symbols Nerd Font", "Hack Nerd Font Mono",
			"MesloLGS NF", "CaskaydiaCove NFM", "MonaspiceNe NFP", "Iosevka Nerd Font",
			// PostScript names with a concatenated suffix, as macOS preferences store them.
			"JetBrainsMonoNFM-Regular", "JetBrainsMonoNFM-Regular 12", "MesloLGSNF-Regular", "HackNFM-Regular 13",
			"JetBrainsMonoNerdFont-Regular",
			// The spelled-out form in any case.
			"jetbrainsmono nerd font", "JETBRAINSMONO NERD FONT",
			// Stacks take the union.
			"Menlo, Symbols Nerd Font", "Cascadia Mono PL, MesloLGS NF",
			// Quotes and blanks.
			`"MesloLGS NF"`, "'MesloLGS NF'", "  MesloLGS NF  ",
		}},
		{output.WedgeOnly, []string{
			// Powerline patches carry the triangles, not the half-circles.
			"Cascadia Mono PL", "Cascadia Code PL", "CascadiaMonoPL-Regular", "Fira Code Powerline", "Meslo LG S DZ PL",
			"fira code powerline", "Cascadia Mono, Cascadia Mono PL",
		}},
		{output.NerdNone, []string{
			"Menlo", "Menlo-Regular 13", "Monaco", "Monaco 12", "SF Mono", "SFMono-Regular", "SFMonoTerminal-Regular",
			"Courier New", "Fira Code", "JetBrains Mono", "Hack", "Consolas", "Cascadia Mono", "IBM Plex Mono",
			"Inconsolata", "PragmataPro Mono Liga", "Helvetica Neue", "Arial",
			// NF lookalikes.
			"NFL Team Mono", "CONFLUENCE Sans", "Info Display", "Confluent Mono",
			"'Monaco', 'Menlo', monospace", "", "   ", ",,",
		}},
	}
	for _, c := range cases {
		for _, f := range c.fonts {
			if got := FontCaps(f); got != c.caps {
				t.Errorf("FontCaps(%q) = %+v, want %+v", f, got, c.caps)
			}
		}
	}
}
