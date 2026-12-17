package docscheck

import (
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"regexp"
	"strings"
)

var (
	// labelBreak is the HTML of a cell label that starts a new rendered
	// line; a word on each side of it is a word of its own.
	labelBreak = regexp.MustCompile(`(?i)<br\s*/?>|</?(?:div|p|li)\b[^>]*>`)
	labelTag   = regexp.MustCompile(`<[^>]*>`)
)

// errCompressedPage is a page whose labels draw.io stored compressed, so
// they cannot be read.
var errCompressedPage = errors.New("is compressed; save it uncompressed")

// drawioCell is what the vocabulary reads of one cell: its label, its
// style, and the line of the element that holds the label, the <mxCell> or
// the <object> that wraps a cell with data of its own. name is a page's
// name, read from its <diagram> element.
type drawioCell struct {
	line               int
	label, style, name string
}

// drawioText is the cell labels of an uncompressed draw.io file, one piece
// per rendered line, each at the line of its cell's element. A label is
// HTML when its cell's style has html=1: its tags are dropped and its
// entities decoded, so <b>suite</b> is read as suite. Styles, ids and
// geometry are never scanned. A compressed page hides its labels, so it is
// an error rather than a clean file.
func drawioText(src string) ([]scanned, error) {
	var out []scanned
	add := func(c drawioCell) {
		text := c.label
		if strings.Contains(";"+c.style+";", ";html=1;") {
			text = html.UnescapeString(labelTag.ReplaceAllString(labelBreak.ReplaceAllString(text, "\n"), ""))
		}
		for _, piece := range strings.Split(strings.ReplaceAll(text, " ", " "), "\n") {
			if strings.TrimSpace(piece) != "" {
				out = append(out, scanned{line: c.line, text: piece})
			}
		}
	}
	dec := xml.NewDecoder(strings.NewReader(src))
	line, at := 1, 0
	var wrapper *drawioCell
	inPage, page := false, ""
	for {
		off := int(dec.InputOffset())
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			line += strings.Count(src[at:off], "\n")
			at = off
			c := drawioCell{line: line}
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "value", "label":
					c.label = a.Value
				case "style":
					c.style = a.Value
				case "name":
					c.name = a.Value
				}
			}
			switch t.Name.Local {
			case "diagram":
				inPage, page = true, c.name
			case "object", "UserObject":
				wrapper = &c
			case "mxCell":
				if wrapper != nil {
					wrapper.style = c.style
					c = *wrapper
				}
				add(c)
			}
		case xml.CharData:
			if inPage && strings.TrimSpace(string(t)) != "" {
				return nil, fmt.Errorf("page %q %w", page, errCompressedPage)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "object", "UserObject":
				wrapper = nil
			case "diagram":
				inPage = false
			}
		}
	}
}
