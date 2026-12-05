package tool

// menu_items rendering shared by every platform (macOS has the only live
// implementation; the renderer is plain formatting).

import (
	"fmt"
	"strings"
)

type desktopMenuItem struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Shortcut  string `json:"shortcut"`
	Submenu   bool   `json:"submenu"`
	Separator bool   `json:"separator"`
}

// renderMenuItems is shared by every platform's menu_items (macOS has the
// only live implementation; the renderer is plain formatting).
func renderMenuItems(name string, p desktopParams, menus []string, items []desktopMenuItem, errMsg string) Result {
	if errMsg != "" {
		if len(menus) > 0 {
			return Result{IsError: true, Content: fmt.Sprintf("%s. Menu bar: %s", errMsg, strings.Join(menus, " | "))}
		}
		return Result{IsError: true, Content: errMsg}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Menu %q", name)
	if app := strings.TrimSpace(p.App); app != "" {
		fmt.Fprintf(&sb, " of %s", app)
	}
	if p.Open {
		sb.WriteString(" (opened; its items are in the observation with @d refs)")
	}
	sb.WriteString(":\n")
	n := 0
	for _, it := range items {
		if it.Separator {
			sb.WriteString("  ---\n")
			continue
		}
		n++
		label := it.Name
		if label == "" {
			label = "(unnamed)"
		}
		fmt.Fprintf(&sb, "  %2d. %s", n, label)
		if it.Submenu {
			sb.WriteString(" (submenu)")
		}
		if it.Shortcut != "" {
			fmt.Fprintf(&sb, "  [%s]", it.Shortcut)
		}
		if !it.Enabled {
			sb.WriteString("  (disabled)")
		}
		sb.WriteString("\n")
	}
	if n == 0 {
		sb.WriteString("  (no items)\n")
	}
	fmt.Fprintf(&sb, "Menu bar: %s\nPick with menu_select \"%s > <item name>\" or click ref=@dN from the observation.",
		strings.Join(menus, " | "), name)
	return Result{Content: strings.TrimRight(sb.String(), "\n")}
}

func jsStringLiteral(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			sb.WriteString(`\"`)
		case '\\':
			sb.WriteString(`\\`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&sb, `\u%04x`, r)
			} else {
				sb.WriteRune(r)
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}
