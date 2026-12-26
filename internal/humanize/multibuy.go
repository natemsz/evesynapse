package humanize

import (
	"strconv"
	"strings"
)

// Multibuy is a list for the game's Multibuy window: one
// "name<TAB>quantity" line for each name, in the order they were added.
type Multibuy struct {
	names []string
	qty   map[string]int64
}

// Add puts qty of an item on the list, on top of what is there. An item
// without a name or a quantity is left out.
func (m *Multibuy) Add(name string, qty int64) {
	if name == "" || qty <= 0 {
		return
	}
	if m.qty == nil {
		m.qty = map[string]int64{}
	}
	if m.qty[name] == 0 {
		m.names = append(m.names, name)
	}
	m.qty[name] += qty
}

// String is the text to paste, "" when nothing is on the list.
func (m *Multibuy) String() string {
	lines := make([]string, len(m.names))
	for i, name := range m.names {
		lines[i] = name + "\t" + strconv.FormatInt(m.qty[name], 10)
	}
	return strings.Join(lines, "\n")
}
