package app

import (
	"math"
	"strconv"
	"strings"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// quietControl shares the quiet pill's fill without fading its text.
func quietControl(c *ui.Context, el ui.Element) ui.Element {
	tok := currentTokens(c)
	formPointer(el).Radius(theme.Capsule).TextColor(tok.Text)
	switch {
	case el.IsDisabled():
		el.Background(tok.Fill)
	case el.Pressed():
		el.Background(tok.Text.Alpha(0.14))
	case el.Hovered():
		el.Background(tok.Text.Alpha(0.10))
	default:
		el.Background(tok.Fill)
	}
	return el
}

func formSelect(c *ui.Context, selected *string, options []string) ui.Element {
	return formSelectContent(c, selected, options, func(label string) {
		ui.Text(c, label).FontSize(theme.Body).TextColor(currentTokens(c).Text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
	})
}

// SelectBase retains the native popup, keyboard, focus and Changed semantics.
func formSelectContent(c *ui.Context, selected *string, options []string, content func(string)) ui.Element {
	tok := currentTokens(c)
	sel := ui.SelectBase(c, selected)
	quietControl(c, sel.Trigger).Padding(theme.Space(1.5), theme.Space(3.5)).Gap(theme.Space(1.5)).MinWidth(theme.Space(35)).Children(func() {
		content(*selected)
		ui.Icon(c, icons.Collapse.SVG).Size(12, 12).TextColor(tok.TextMuted).Shrink(0)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Padding(theme.Space(1)).Radius(theme.RadiusCard).Background(tok.Inset).Border(1, tok.Line).MaxHeight(menuHeight)
		gutterScroll(c, ui.Scroll(c).MaxHeight(menuHeight)).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for _, option := range options {
					c.Key(option)
					item := formDisabled(sel.Item(option), false).Padding(theme.Space(1.5), theme.Space(2)).Gap(theme.Space(1.5)).Radius(theme.RadiusSmall)
					if item.Highlighted() {
						item.Background(tok.Press)
					} else if option == *selected {
						item.Background(tok.Fill)
					}
					item.Children(func() { content(option) })
				}
			})
		})
	})
	return sel.Trigger
}

func formSwitch(c *ui.Context, on *bool) ui.Element {
	return formDisabled(ui.Switch(c, on), false)
}

func formCheckbox(c *ui.Context, checked *bool, label string) ui.Element {
	return formDisabled(ui.Checkbox(c, checked, label), false)
}

// MyGo's disabled nodes keep an explicit cursor, so set both together.
func formDisabled(el ui.Element, disabled bool) ui.Element {
	el.Disabled(disabled)
	return formPointer(el)
}

func formPointer(el ui.Element) ui.Element {
	if el.IsDisabled() {
		return el.Cursor(ui.CursorDefault)
	}
	return el.Cursor(ui.CursorPointer)
}

// sideLabelWidth is the width of a sideForm's labels in every language:
// a longer label wraps rather than widening the column and narrowing every
// control beside it.
var sideLabelWidth = theme.Space(30)

// sideForm is ui.Form with its labels in a column of sideLabelWidth; its
// fields are sideField.
func sideForm(c *ui.Context, fn func()) ui.Element {
	return ui.Column(c).Gap(theme.Space(3)).FillWidth().Children(fn)
}

// sideField is ui.Field in a sideForm: its label, at the right of
// sideLabelWidth and level with the first line of the controls fn builds
// beside it. The label names them as a group, and a click on it focuses
// the first, as a Field's does.
func sideField(c *ui.Context, label string, fn func()) ui.Element {
	return ui.Row(c).Gap(theme.Space(3)).AlignItems(ui.Baseline).FillWidth().Children(func() {
		l := ui.Text(c, label).Width(sideLabelWidth).Shrink(0).TextAlign(ui.End)
		in := ui.Column(c).Gap(theme.Space(1.5)).Grow(1).MinWidth(0).Children(fn)
		if label != "" {
			in.Role(ui.RoleGroup).LabelledBy(l)
		}
	})
}

func formTextInput(c *ui.Context, value *string) ui.Element {
	return ui.TextInput(c, value).Background(currentTokens(c).Fill).Radius(theme.RadiusControl)
}

func formTextArea(c *ui.Context, value *string) ui.Element {
	return ui.TextArea(c, value).Background(currentTokens(c).Fill).Radius(theme.RadiusControl)
}

// formCombobox lights its options in the neutral tint the selects use,
// not MyGo's solid accent: the options take the theme's Accent and
// AccentText as they build, so those are swapped for the call; the field's
// focus border and caret read the accent as they paint, after it is back.
func formCombobox(c *ui.Context, selected *string, options []string) ui.Element {
	tok := currentTokens(c)
	th := c.Theme()
	accent, accentText := th.Accent, th.AccentText
	th.Accent, th.AccentText = tok.Press, tok.Text
	defer func() { th.Accent, th.AccentText = accent, accentText }()
	return ui.Combobox(c, selected, options).Background(tok.Fill).Radius(theme.RadiusControl)
}

// formComboInput is a text input editing *text that also offers options:
// a click or Down lists them all, typing lists those containing the text,
// and choosing one puts it in *text. Unlike formCombobox, which keeps only
// an option, whatever is typed stays, for the caller to check.
func formComboInput(c *ui.Context, text *string, options []string) ui.Element {
	tok := currentTokens(c)
	th := c.Theme()
	cb := ui.ComboboxBase(c, text)
	in := cb.Input.Padding(theme.Space(1.5), theme.Space(2.5)).Radius(theme.RadiusControl).Background(tok.Fill).TextColor(tok.Text)
	border := th.Border
	if in.Focused() {
		border = th.Accent
	}
	in.Border(1, border)
	cb.Popup(func(panel ui.Element) {
		panel.Padding(theme.Space(1)).Radius(theme.RadiusCard).Background(tok.Inset).Border(1, tok.Line).MaxHeight(menuHeight)
		gutterScroll(c, ui.Scroll(c).MaxHeight(menuHeight)).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				q := strings.TrimSpace(*text)
				for _, option := range options {
					if cb.Filtering() && !strings.Contains(option, q) {
						continue
					}
					c.Key(option)
					item := formPointer(cb.Item(option)).Padding(theme.Space(1.5), theme.Space(2)).Radius(theme.RadiusSmall)
					if item.Highlighted() {
						item.Background(tok.Press)
					} else if option == q {
						item.Background(tok.Fill)
					}
					item.Children(func() {
						ui.Text(c, option).FontSize(theme.Body).TextColor(tok.Text).SingleLine()
					})
				}
			})
		})
	})
	if v, ok := cb.Chosen(); ok {
		*text = v
		in.SetChanged()
	}
	return in
}

func formSegmented(c *ui.Context, selected *int, disabled bool, labels ...string) ui.Element {
	return segmentedControl(c, selected, disabled, labels, theme.Space(3), func(i int, col ui.Color) {
		ui.Text(c, labels[i]).FontSize(theme.Footnote).FontWeight(500).TextColor(col).SingleLine()
	})
}

// segmentedControl is the one look of a segmented choice: a capsule track
// of the segments, the selected one raised on it. content draws segment i
// in col; padX is a segment's horizontal padding.
func segmentedControl(c *ui.Context, selected *int, disabled bool, labels []string, padX float32, content func(i int, col ui.Color)) ui.Element {
	tok := currentTokens(c)
	parts := ui.SegmentedBase(c, selected, len(labels))
	parts.Track.Disabled(disabled)
	formPointer(parts.Track).AlignItems(ui.Stretch).Padding(theme.Space(0.5)).Gap(theme.Space(0.5)).Radius(theme.Capsule).Background(tok.Fill).Children(func() {
		for i, label := range labels {
			el := formPointer(parts.Segment(i)).Label(label).Padding(theme.Space(1), padX).Gap(theme.Space(1.5)).Radius(theme.Capsule).AlignItems(ui.Center)
			col := tok.TextMuted
			switch {
			case i == *selected:
				theme.Shadow(tok.Card).On(el.Background(tok.Inset))
				col = tok.Text
			case el.Hovered() && !el.IsDisabled():
				el.Background(tok.Hover)
			}
			el.Children(func() { content(i, col) })
		}
	})
	return parts.Track
}

type numberInputKey struct{}

type numberInputState struct {
	text    string
	synced  float64
	focused bool
}

func numberDecimals(step float64) int {
	if s := strconv.FormatFloat(step, 'f', -1, 64); strings.Contains(s, ".") {
		return len(s) - strings.IndexByte(s, '.') - 1
	}
	return 0
}

func clampNumber(v, lo, hi float64, decimals int) float64 {
	v = math.Max(lo, math.Min(hi, v))
	p := math.Pow(10, float64(decimals))
	v = math.Round(v*p) / p
	v = math.Max(lo, math.Min(hi, v))
	if v == 0 {
		v = 0 // avoid -0
	}
	return v
}

func parseNumber(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// formNumberInput edits *value within [lo, hi], stepping by step on Up/Down
// and the −/+ buttons. Typed text is committed and clamped to [lo, hi] on
// Enter or when focus leaves the field rather than on each intermediate
// keystroke; invalid or empty text restores *value.
func formNumberInput(c *ui.Context, value *float64, lo, hi, step float64, label string, disabled bool) bool {
	t := c.Theme()
	m := locales.In(c.Locale())
	decimals := numberDecimals(step)
	format := func(v float64) string { return strconv.FormatFloat(v, 'f', decimals, 64) }

	row := ui.Row(c).Gap(t.Space(1)).Shrink(0).AlignItems(ui.Center).Disabled(disabled)
	st := ui.Local(row, numberInputKey{}, func() numberInputState {
		return numberInputState{text: format(*value), synced: *value}
	})
	if *value != st.synced {
		st.text = format(*value)
		st.synced = *value
	}
	rowDisabled := row.IsDisabled()
	changed := false
	set := func(v float64) {
		v = clampNumber(v, lo, hi, decimals)
		if v != *value {
			*value = v
			changed = true
		}
		st.synced = *value
		st.text = format(*value)
	}
	commit := func() {
		if v, ok := parseNumber(st.text); ok {
			set(v)
		} else {
			st.synced = *value
			st.text = format(*value)
		}
	}
	stepBase := func() float64 {
		if v, ok := parseNumber(st.text); ok {
			return clampNumber(v, lo, hi, decimals)
		}
		return *value
	}

	row.Children(func() {
		in := ui.TextInput(c.Key("in"), &st.text).Width(t.Space(20)).Shrink(1).MinWidth(0)
		if label != "" {
			in.Label(label)
		}
		focused := in.Focused()
		focusLeft := in.FocusLeft()
		if !rowDisabled {
			switch {
			case in.Submitted() || focusLeft || (st.focused && !focused):
				commit()
			case focused && st.text != format(*value) && in.Shortcut(0, ui.KeyEscape):
				st.text = format(*value)
			case in.Shortcut(0, ui.KeyUp):
				set(stepBase() + step)
			case in.Shortcut(0, ui.KeyDown):
				set(stepBase() - step)
			case !focused && st.text != format(*value):
				st.text = format(*value)
			}
			st.focused = focused
		} else {
			st.focused = false
			if st.text != format(*value) {
				st.text = format(*value)
			}
		}

		cur := stepBase()
		for _, b := range []struct {
			key, glyph, tip string
			delta           float64
		}{
			{"dec", "−", m.NumberDecrease(), -step},
			{"inc", "+", m.NumberIncrease(), step},
		} {
			off := rowDisabled || (b.delta < 0 && cur <= lo) || (b.delta > 0 && cur >= hi)
			btn := formDisabled(ui.Button(c.Key(b.key), b.glyph), off).
				Padding(t.Space(1), t.Space(2)).Label(b.tip).TextColor(t.Text)
			if !off && btn.Clicked() {
				set(stepBase() + b.delta)
			}
		}
	})
	return changed
}
