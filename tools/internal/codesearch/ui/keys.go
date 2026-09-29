package ui

// nav is a movement shared by the results and preview panes.
type nav int

const (
	navNone nav = iota
	navUp
	navDown
	navLeft
	navRight
	navPageUp
	navPageDown
	navHalfUp
	navHalfDown
	navTop
	navBottom
	navPrevFile
	navNextFile
)

// parseNav maps a key (as reported by bubbletea) to a movement, accepting
// both vim-style and conventional keys. "gg" is synthesised by the caller.
func parseNav(k string) nav {
	switch k {
	case "k", "up":
		return navUp
	case "j", "down":
		return navDown
	case "h", "left":
		return navLeft
	case "l", "right":
		return navRight
	case "ctrl+b", "pgup":
		return navPageUp
	case "ctrl+f", "pgdown":
		return navPageDown
	case "ctrl+u":
		return navHalfUp
	case "ctrl+d":
		return navHalfDown
	case "gg", "home":
		return navTop
	case "G", "end":
		return navBottom
	case "{":
		return navPrevFile
	case "}":
		return navNextFile
	}
	return navNone
}
