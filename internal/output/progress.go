package output

import "strings"

// PublicProgress retains public messages and tool notices in arrival order.
// Native completed snapshots correct the same item rather than duplicating it.
type PublicProgress struct {
	items []string
	byID  map[string]int
}

func (p *PublicProgress) Message(id, text string) {
	if p.byID == nil {
		p.byID = make(map[string]int)
	}
	if at, ok := p.byID[id]; ok {
		p.items[at] = text
		return
	}
	p.byID[id] = len(p.items)
	p.items = append(p.items, text)
}
func (p *PublicProgress) Append(text string) { p.items = append(p.items, text) }
func (p *PublicProgress) Text() string       { return strings.Join(p.items, "\n") }
