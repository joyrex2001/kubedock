package md2text

import (
	"bufio"
	"fmt"
	"regexp"
	"strings"
)

// ToText will convert given markdown to a ascii text and
// wraps the text to fit within given width.
func ToText(text string, cols int) string {
	var res strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(text))
	raw := false
	render := true
	table := []string{}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "```") {
			raw = !raw
			continue
		}

		if strings.HasPrefix(line, "[skip_render_start]") {
			render = false
			continue
		}

		if strings.HasPrefix(line, "[skip_render_end]") {
			render = true
			continue
		}

		if !render {
			continue
		}

		if strings.HasPrefix(line, "|") {
			table = append(table, line)
			continue
		} else {
			if len(table) > 0 {
				res.WriteString(renderTable(table))
				table = []string{}
			}
		}

		if !raw {
			line = convertHeader(line)
			res.WriteString(wrapString(line, cols))
		} else {
			res.WriteString("  " + line)
		}
		res.WriteString("\n")
	}

	return res.String()
}

// wrapString will wrap a string into multiple lines in order to make it
// fit the given maximum column width.
func wrapString(text string, cols int) string {
	var res strings.Builder
	line := ""
	for w := range strings.SplitSeq(text, " ") {
		if len(w)+len(line) < cols {
			if line != "" {
				line += " "
			}
			line += w
		} else {
			res.WriteString(line)
			line = "\n" + w
		}
	}
	res.WriteString(line)
	return res.String()
}

// convertHeader will convert a markdown header to an
// ascii alternative.
func convertHeader(text string) string {
	re1 := regexp.MustCompile("(?m)^((#+) +(.*$))")
	sub := re1.FindAllStringSubmatch(text, -1)
	for i := range sub {
		ch := ""
		n := len(sub[i][3])
		switch len(sub[i][2]) {
		case 1:
			ch = "\n" + strings.Repeat("=", n)
		case 2:
			ch = "\n" + strings.Repeat("-", n)
		}
		text = strings.ReplaceAll(text, sub[i][1], sub[i][3]+ch)
	}

	re2 := regexp.MustCompile(`(?m)\(http[^\)]*\)`)
	text = re2.ReplaceAllString(text, "")

	return text
}

// renderTable will render a markdown to text.
func renderTable(rows []string) string {
	var out strings.Builder

	headers := strings.Split(strings.Trim(rows[0], "|"), "|")
	data := make([][]string, len(rows)-2)

	for i := 2; i < len(rows); i++ {
		data[i-2] = strings.Split(strings.Trim(rows[i], "|"), "|")
	}

	colWidths := make([]int, len(headers))
	for i, header := range headers {
		colWidths[i] = len(header)
		for _, row := range data {
			if len(row[i]) > colWidths[i] {
				colWidths[i] = len(row[i])
			}
		}
	}

	out.WriteString(renderLine(colWidths))
	out.WriteString(renderRow(headers, colWidths))
	out.WriteString(renderLine(colWidths))
	for _, row := range data {
		out.WriteString(renderRow(row, colWidths))
	}
	out.WriteString(renderLine(colWidths))

	return out.String()
}

// renderRow will render a row within a markdown table.
func renderRow(row []string, colWidths []int) string {
	var out strings.Builder
	for i, cell := range row {
		fmt.Fprintf(&out, "| %-*s ", colWidths[i], cell)
	}
	out.WriteString("|\n")
	return out.String()
}

// renderLine will render a divider line in a markdown table.
func renderLine(colWidths []int) string {
	var out strings.Builder
	for _, width := range colWidths {
		out.WriteString("+")
		for i := 0; i < width+2; i++ {
			out.WriteString("-")
		}
	}
	out.WriteString("+\n")
	return out.String()
}
