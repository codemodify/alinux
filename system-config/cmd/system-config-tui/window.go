package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/form"
	"github.com/codemodify/alinux/system-config/rpc"
	"github.com/codemodify/alinux/system-config/settings"
	colors "goframework.io/terminal-colors"
	ui "goframework.io/terminal-ui"
	widgets "goframework.io/terminal-ui-widgets"
)

// window is the areas at the left and the chosen one's page at the right.
type window struct {
	service rpc.Service
	app     *ui.App
	root    *ui.Flex
	areas   []settings.Area
	rows    []row // the list: the groups' headings and the pages
	list    *widgets.List
	page    *ui.Flex
	scroll  *widgets.ScrollView
	status  *widgets.Label
	current string // the area shown
	asked   int    // counts pages asked for, so that a late one is dropped
	leave   func() // stops watching the area shown
	waiting bool   // the question whether to keep a change shows
	trying  bool   // the next Apply is a Try: for now
	shown   settings.Area
	// held are the values set and not applied yet, by section ("area/section"):
	// they outlast the page being drawn again, and going to another page.
	held  map[string]settings.Values
	forms map[string]*form.Form // the records shown, by "area/section/record"
	bar   *ui.Flex              // Reset and Apply, under the page
	// part is the section to bring into view once the page is drawn, as a settings
	// link names it.
	part string
	// approved is until when an administrator's approval of this program's changes
	// holds, as the service said after the last change.
	approved time.Time
}

// row is a line of the list: a page, or a group's heading (area is -1).
type row struct {
	title string
	area  int
}

// sidebar lists the pages under their groups' headings. A group of one page of the
// same name needs no heading.
func sidebar(areas []settings.Area) []row {
	var rows []row
	for i, a := range areas {
		if a.Group != "" && (i == 0 || areas[i-1].Group != a.Group) {
			alone := (i+1 == len(areas) || areas[i+1].Group != a.Group) && a.Title == a.GroupTitle
			if !alone {
				rows = append(rows, row{a.GroupTitle, -1})
			}
		}
		rows = append(rows, row{a.Title, i})
	}
	return rows
}

func newWindow() *window {
	w := &window{page: ui.Column(), status: widgets.NewLabel(""), held: map[string]settings.Values{}, forms: map[string]*form.Form{}}
	w.list = widgets.NewList(0, func(p *ui.Painter, i int, style ui.Style) {
		if r := w.rows[i]; r.area < 0 {
			style.Attributes |= colors.Faint
			p.Text(0, 0, r.title, style)
		} else {
			p.Text(2, 0, r.title, style)
		}
	})
	w.list.SetName("areas")
	w.list.SetWidth(ui.Cells(28))
	w.list.SetBorder(true, "Settings")
	w.list.OnSelect(func(i int) {
		// A heading shows its group's first page.
		for ; i < len(w.rows); i++ {
			if a := w.rows[i].area; a >= 0 {
				w.show(w.areas[a].ID)
				return
			}
		}
	})
	w.list.OnActivate(func(int) { w.enterPage() })
	w.page.SetGap(1)
	w.scroll = widgets.NewScrollView(w.page)
	w.scroll.SetWidth(ui.Fill(1))
	w.scroll.SetBorder(true, "")
	w.scroll.SetPadding(ui.Edges{Left: 1, Right: 1})
	body := ui.Row(w.list, w.scroll)
	body.SetHeight(ui.Fill(1))
	hints := widgets.NewKeyHints()
	hints.SetCommands("window.history", "window.refresh", "window.quit")
	hints.SetWidth(ui.Fill(1))
	apply := widgets.NewButton("Apply", func() { w.applyHeld("") })
	apply.SetName("page/apply")
	apply.SetPrimary(true)
	reset := widgets.NewButton("Reset", w.reset)
	reset.SetName("page/reset")
	try := widgets.NewButton("Try", func() { w.trying = true; w.applyHeld("") })
	try.SetName("page/try")
	w.bar = ui.Row(reset, try, apply)
	w.bar.SetGap(2)
	w.bar.SetJustify(ui.JustifyEnd)
	w.bar.SetHidden(true)
	w.root = ui.Column(body, w.bar, ui.Row(hints, w.status))
	return w
}

func (w *window) run(options ui.Options) error {
	w.app = ui.New(options)
	w.start()
	return w.app.Run(w.root)
}

// start adds what needs the app; it may run before the first frame.
func (w *window) start() {
	w.app.AddCommand(ui.Command{Name: "window.history", Title: "Changes", Keys: []string{"f2"}, Run: w.history})
	w.app.AddCommand(ui.Command{Name: "window.refresh", Title: "Refresh", Keys: []string{"f5"}, Run: w.refresh})
	w.app.AddCommand(ui.Command{Name: "window.quit", Title: "Quit", Keys: []string{"f10", "ctrl+q"}, Run: w.app.Quit})
	w.app.AddCommand(ui.Command{Name: "window.areas", Title: "Back to the list", Keys: []string{"escape"}, Hidden: true, Run: w.list.Focus})
	w.background(func(ctx context.Context) func() {
		areas, err := w.service.Areas(ctx)
		_, pending, _ := w.service.History(ctx)
		return func() {
			if err != nil {
				w.message(err.Error(), settings.Area{Title: "Settings"})
				return
			}
			w.areas, w.rows = areas, sidebar(areas)
			w.list.SetCount(len(w.rows))
			w.list.SetSelected(0)
			w.list.Focus()
			switch {
			case w.current != "": // a settings link named it
				w.goTo(w.current, w.part)
			default:
				w.show(areas[0].ID)
			}
			w.settle(pending)
			w.app.Go(w.followPages)
		}
	})
}

// pagesEvery is how often the list of pages is read again: a page of devices comes
// when one is plugged in, and goes when the last is taken out.
var pagesEvery = 3 * time.Second

// followPages reads the list of pages again and again, and shows it where it changed.
func (w *window) followPages(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pagesEvery):
		}
		areas, err := w.service.Areas(ctx)
		if err != nil {
			continue
		}
		w.app.Do(func() {
			same := len(areas) == len(w.areas)
			for i := 0; same && i < len(areas); i++ {
				same = areas[i].ID == w.areas[i].ID
			}
			if same {
				return
			}
			w.areas, w.rows = areas, sidebar(areas)
			w.list.SetCount(len(w.rows))
			for i, r := range w.rows {
				if r.area >= 0 && areas[r.area].ID == w.current {
					w.list.SetSelected(i)
				}
			}
		})
	}
}

// background works off the screen's goroutine, then shows the result on it.
func (w *window) background(work func(ctx context.Context) func()) {
	w.app.Go(func(ctx context.Context) {
		if show := work(ctx); show != nil {
			w.app.Do(show)
		}
	})
}

func (w *window) enterPage() {
	for _, child := range w.page.Children() {
		if focusFirst(child) {
			return
		}
	}
}

func focusFirst(widget ui.Widget) bool {
	node := ui.NodeOf(widget)
	if node.Focusable() && !node.Hidden() {
		if _, label := widget.(*widgets.Label); !label {
			node.Focus()
			return true
		}
	}
	for _, child := range node.Children() {
		if focusFirst(child) {
			return true
		}
	}
	return false
}

func (w *window) refresh() { w.show(w.current) }

// goTo shows a page, chosen in the list too, and brings a section of it into view if
// part is not "".
func (w *window) goTo(page, part string) {
	for i, r := range w.rows {
		if r.area >= 0 && w.areas[r.area].ID == page {
			w.list.SetSelected(i)
		}
	}
	w.part = part
	w.current = ""
	w.show(page)
}

// show reads an area and draws its page.
func (w *window) show(area string) {
	if area == "" {
		return
	}
	again := area == w.current
	w.current = area
	w.asked++
	asked := w.asked
	w.status.SetText("Reading… ")
	if w.leave != nil {
		w.leave()
	}
	watching, leave := context.WithCancel(context.Background())
	w.leave = leave
	// say runs on the screen's goroutine, unless another page was asked for since.
	say := func(show func()) {
		w.app.Do(func() {
			if asked == w.asked {
				w.marks()
				show()
			}
		})
	}
	w.app.Go(func(app context.Context) {
		defer context.AfterFunc(app, leave)()
		for {
			err := w.service.Watch(watching, area, func(a settings.Area) {
				say(func() {
					if again && a.ID == w.shown.ID {
						came, went := settings.DevicesChanged(w.shown.Sections, a.Sections)
						var news []string
						for _, d := range came {
							news = append(news, "Connected: "+d)
						}
						for _, d := range went {
							news = append(news, "Removed: "+d)
						}
						if len(news) > 0 {
							w.status.SetText(strings.Join(news, ". ") + " ")
						}
					}
					w.draw(a, again)
					again = true
				})
			})
			if watching.Err() != nil {
				return
			}
			say(func() {
				a := settings.Area{Title: area}
				for _, known := range w.areas {
					if known.ID == area {
						a = known
					}
				}
				w.message(err.Error(), a)
			})
			select { // it may come back, as after an update
			case <-watching.Done():
				return
			case <-time.After(tryAgain):
			}
		}
	})
}

const tryAgain = 3 * time.Second

func (w *window) message(text string, a settings.Area) {
	w.scroll.SetBorder(true, a.Title)
	w.page.Clear()
	clear(w.forms)
	w.bar.SetHidden(true)
	l := widgets.NewLabel(text)
	l.SetWrap(true)
	w.page.Add(l)
}

// draw replaces the page. Drawn again, it keeps the focus and the rows chosen.
func (w *window) draw(a settings.Area, again bool) {
	focused, rows := "", map[string]int{}
	if again {
		if f := w.app.Focused(); f != nil {
			focused = ui.NodeOf(f).Name()
		}
		for _, s := range a.Sections {
			if t, ok := w.app.Find("rows/" + s.ID).(*widgets.Table); ok {
				rows[s.ID] = t.Selected()
			}
		}
	}
	inPage := strings.Contains(focused, "/")
	// A field of a form: its section and its name.
	inForm, field := "", ""
	if f := w.app.Focused(); again && f != nil {
		for key, form := range w.forms {
			for _, item := range form.Items() {
				if within(item, f) {
					inForm, field = key, item.Name()
				}
			}
		}
	}
	w.scroll.SetBorder(true, a.Title)
	w.page.Clear()
	clear(w.forms)
	w.shown = a
	if len(a.Sections) == 0 {
		w.message("This machine has nothing to set here.", a)
	}
	var wanted ui.Widget
	for _, s := range a.Sections {
		box := w.section(a, s, rows[s.ID])
		if s.ID == w.part {
			wanted = box
		}
		w.page.Add(box)
	}
	if len(a.Related) > 0 {
		// Pages people look for next.
		title := widgets.NewLabel("Related settings")
		title.SetTone(widgets.ToneAccent)
		var links []ui.Widget
		for _, r := range a.Related {
			b := widgets.NewButton(r.Title, func() { w.goTo(r.ID, "") })
			b.SetName("related/" + r.ID)
			links = append(links, b)
		}
		row := ui.Row(links...)
		row.SetGap(2)
		w.page.Add(ui.Column(title, row))
	}
	w.bar.SetHidden(len(w.forms) == 0)
	w.marks()
	if w.part != "" {
		w.part = ""
		if wanted != nil && focusFirst(wanted) {
			return
		}
	}
	if inForm != "" {
		if f := w.forms[inForm]; f != nil && f.Item(field) != nil {
			ui.NodeOf(f.Item(field).Field()).Focus()
			return
		}
	}
	if !again {
		w.scroll.ScrollTo(0)
	}
	if inPage {
		if f := w.app.Find(focused); f != nil {
			ui.NodeOf(f).Focus()
		} else {
			w.enterPage()
		}
	}
}

func (w *window) section(a settings.Area, s settings.Section, row int) ui.Widget {
	column := ui.Column()
	title := widgets.NewLabel(s.Title)
	title.SetTone(widgets.ToneAccent)
	column.Add(title)
	if note := adminNote(s); note != "" {
		mark := widgets.NewLabel(note)
		mark.SetTone(widgets.ToneMuted)
		column.Add(mark)
	}
	if s.Help != "" {
		help := widgets.NewLabel(s.Help)
		help.SetTone(widgets.ToneMuted)
		help.SetWrap(true)
		column.Add(help)
	}
	var buttons []ui.Widget
	button := func(name, title string, press func()) {
		b := widgets.NewButton(title, press)
		b.SetName("action/" + s.ID + "/" + name)
		buttons = append(buttons, b)
	}
	// record shows a record's values, ready to be changed.
	record := func(r settings.Record) {
		for _, f := range r.Fields(s.Fields) {
			if !f.ReadOnly || f.Kind == settings.Secret || r.Values[f.ID] == "" || !r.Has(f.ID) {
				continue
			}
			name := widgets.NewLabel(f.Title)
			name.SetWidth(ui.Cells(34))
			value := widgets.NewLabel(f.Show(r.Values[f.ID]))
			value.SetWidth(ui.Fill(1))
			column.Add(ui.Row(name, value))
		}
		if s.Settable() {
			column.Add(w.fields(a, s, r))
		}
	}
	switch {
	case (s.Pick || s.Each) && len(s.Records) > 0:
		// Each device, one after another: a terminal has room to scroll, not to choose.
		for _, r := range s.Records {
			name := widgets.NewLabel(r.Title)
			name.SetMargin(ui.Edges{Top: 1})
			column.Add(name)
			record(r)
			var own []ui.Widget
			if len(r.Defaults) > 0 {
				b := widgets.NewButton("Defaults", func() { w.defaults(a, s, r) })
				b.SetName("action/" + s.ID + "/" + r.Key + "/defaults")
				own = append(own, b)
			}
			for _, action := range r.Actions {
				b := widgets.NewButton(action.Title, func() { w.do(a, s, r, action) })
				b.SetName("action/" + s.ID + "/" + r.Key + "/" + action.ID)
				own = append(own, b)
			}
			if len(own) > 0 {
				line := ui.Row(own...)
				line.SetGap(1)
				column.Add(line)
			}
		}
	case s.List:
		if len(s.Records) == 0 {
			none := widgets.NewLabel(cmp.Or(s.None, "None"))
			none.SetTone(widgets.ToneMuted)
			column.Add(none)
		} else {
			column.Add(w.table(a, s, row))
		}
	case len(s.Records) > 0:
		r := s.Records[0]
		record(r)
		for _, action := range r.Actions {
			button(action.ID, action.Title, func() { w.do(a, s, r, action) })
		}
	}
	for _, action := range s.Actions {
		button(action.ID, action.Title, func() { w.do(a, s, settings.Record{}, action) })
	}
	if len(buttons) > 0 {
		line := ui.Row(buttons...)
		line.SetGap(1)
		line.SetWrap(true)
		line.SetMargin(ui.Edges{Top: 1})
		column.Add(line)
	}
	return column
}

// fields shows a section's values, each ready to be changed. A change waits for
// Apply, or Ctrl+S.
func (w *window) fields(a settings.Area, s settings.Section, r settings.Record) ui.Widget {
	key := a.ID + "/" + s.ID + "/" + r.Key
	values := maps.Clone(r.Values)
	maps.Copy(values, w.held[key])
	var has []settings.Field
	for _, f := range r.Fields(s.Fields) {
		if r.Has(f.ID) {
			has = append(has, f)
		}
	}
	f := form.New(has, values)
	f.SetButtons("", "")
	f.SetScrolls(false)
	f.SetLabelWidth(34)
	f.SetGap(0)
	f.OnCancel(w.list.Focus)
	f.OnSubmit(func(map[string]any) { w.applyHeld("") })
	f.OnEdit = func() {
		held := settings.Values{}
		for id, value := range f.Settings() {
			if value != r.Values[id] {
				held[id] = value
			}
		}
		if len(held) == 0 {
			delete(w.held, key)
		} else {
			w.held[key] = held
		}
		if s.Instant && len(held) > 0 && !typed(r.Fields(s.Fields), held) {
			w.applyHeld(key) // as a volume is: at once; what is typed waits for Enter
			return
		}
		w.marks()
	}
	w.forms[key] = f
	return f
}

// within tells whether widget is inside, or is, outer.
func within(outer, widget ui.Widget) bool {
	for at := widget; at != nil; at = ui.NodeOf(at).Parent() {
		if at == outer {
			return true
		}
	}
	return false
}

// adminNote says what in a section asks for an administrator's password, if anything.
func adminNote(s settings.Section) string {
	actions := slices.ContainsFunc(s.Actions, func(a settings.Action) bool { return a.Admin }) ||
		slices.ContainsFunc(s.Records, func(r settings.Record) bool {
			return slices.ContainsFunc(r.Actions, func(a settings.Action) bool { return a.Admin })
		})
	switch {
	case s.Admin && (len(s.Fields) > 0 || actions):
		return "Changes here ask for an administrator's password"
	case actions:
		return "Some actions here ask for an administrator's password"
	}
	return ""
}

// approval says how long the approval of changes still holds, or "".
func (w *window) approval() string {
	left := time.Until(w.approved)
	if left <= 0 {
		return ""
	}
	if minutes := int((left + time.Minute - 1) / time.Minute); minutes > 1 {
		return fmt.Sprintf("Approved for %d more minutes", minutes)
	}
	return "Approved for another minute"
}

// marks says in the status line which pages have values not applied yet.
func (w *window) marks() {
	var titles []string
	for _, a := range w.areas {
		for key := range w.held {
			if strings.HasPrefix(key, a.ID+"/") {
				titles = append(titles, a.Title)
				break
			}
		}
	}
	approval := w.approval()
	if len(titles) == 0 {
		if approval != "" {
			approval += " "
		}
		w.status.SetText(approval)
		return
	}
	text := "Not applied: " + strings.Join(titles, ", ")
	admin := false
	var commands []string // those of the page shown, as the command that does the same
	for _, sec := range w.shown.Sections {
		for _, r := range sec.Records {
			if held := w.held[w.shown.ID+"/"+sec.ID+"/"+r.Key]; len(held) > 0 {
				commands = append(commands, settings.Command(w.shown.ID, sec, r.Key, held))
				admin = admin || sec.Admin
			}
		}
	}
	switch {
	case admin && approval != "":
		text += ". " + approval
	case admin:
		text += ". Apply asks for an administrator's password"
	}
	if len(commands) > 0 {
		text += ". The same: " + strings.Join(commands, "; ")
	}
	w.status.SetText(text + " ")
}

// reset forgets what was set on the page and shows the values as they are.
func (w *window) reset() {
	for key := range w.held {
		if strings.HasPrefix(key, w.shown.ID+"/") {
			delete(w.held, key)
		}
	}
	w.draw(w.shown, true)
}

// defaults puts a device's own values in its fields, to be applied.
func (w *window) defaults(a settings.Area, s settings.Section, r settings.Record) {
	key := a.ID + "/" + s.ID + "/" + r.Key
	held := settings.Values{}
	for id, v := range r.Defaults {
		if r.Has(id) && r.Values[id] != v {
			held[id] = v
		}
	}
	delete(w.held, key)
	if len(held) > 0 {
		w.held[key] = held
	}
	if s.Instant {
		w.applyHeld(key)
		return
	}
	w.draw(w.shown, true)
	w.marks()
}

// typed tells whether some of the values are typed, and so may be half done.
func typed(fields []settings.Field, values settings.Values) bool {
	for id := range values {
		if f, ok := settings.FindField(fields, id); ok && f.Kind != settings.Switch && f.Kind != settings.Choice && !f.Slide {
			return true
		}
	}
	return false
}

// applyHeld applies what was set on the page, a section at a time, or with only that
// record alone. A mistake stops it, and shows under its field.
func (w *window) applyHeld(only string) {
	type part struct {
		key    string
		s      settings.Section
		r      settings.Record
		values settings.Values
	}
	var parts []part
	for _, s := range w.shown.Sections {
		for _, r := range s.Records {
			key := w.shown.ID + "/" + s.ID + "/" + r.Key
			if f := w.forms[key]; f != nil && len(w.held[key]) > 0 && (only == "" || key == only) {
				if !f.Validate() {
					return
				}
				parts = append(parts, part{key, s, r, w.held[key]})
			}
		}
	}
	area := w.shown.ID
	try := w.trying && len(parts) == 1 // one change is tried at a time
	w.trying = false
	var one func(int)
	one = func(i int) {
		if i == len(parts) {
			w.marks()
			return
		}
		p := parts[i]
		request := settings.Request{Area: area, Section: p.s.ID, Key: p.r.Key, Values: p.values, Try: try}
		w.apply(request, p.s.Title, false, func(err error) bool {
			if err != nil {
				if f := w.forms[p.key]; f != nil {
					return f.ShowError(err)
				}
				return false
			}
			delete(w.held, p.key)
			one(i + 1)
			return false
		})
	}
	one(0)
}

const tableRows = 12

// table shows a section's records. Enter opens what can be done with one.
func (w *window) table(a settings.Area, s settings.Section, row int) ui.Widget {
	var fields []settings.Field
	columns := []widgets.Column{{Title: "Name", Width: ui.Auto()}}
	for _, f := range s.Fields {
		if f.Kind == settings.Secret || f.Hidden {
			continue
		}
		fields = append(fields, f)
		columns = append(columns, widgets.Column{Title: f.Title, Width: ui.Auto()})
	}
	t := widgets.NewTable(columns, len(s.Records), func(row, column int) string {
		r := s.Records[row]
		if column == 0 {
			return r.Title
		}
		return fields[column-1].Show(r.Values[fields[column-1].ID])
	})
	t.SetName("rows/" + s.ID)
	t.SetHeight(ui.Cells(min(len(s.Records), tableRows) + 1))
	t.SetSelected(min(max(row, 0), len(s.Records)-1))
	t.OnActivate(func(i int) { w.menu(a, s, s.Records[i]) })
	return t
}

func (w *window) menu(a settings.Area, s settings.Section, r settings.Record) {
	var items []widgets.MenuItem
	if s.Settable() {
		items = append(items, widgets.MenuItem{Title: "Change…", Run: func() { w.change(a, s, r) }})
	}
	for _, action := range r.Actions {
		items = append(items, widgets.MenuItem{Title: widgets.EscapeMnemonic(action.Title), Run: func() { w.do(a, s, r, action) }})
	}
	if len(items) == 0 {
		items = []widgets.MenuItem{{Title: "Nothing to change", Disabled: true}}
	}
	items = append([]widgets.MenuItem{{Title: widgets.EscapeMnemonic(r.Title), Heading: true}}, items...)
	widgets.ShowMenu(w.app, items, ui.Centered())
}

func (w *window) change(a settings.Area, s settings.Section, r settings.Record) {
	title := s.Title
	if s.List {
		title = r.Title
	}
	w.ask(title, "Apply", r.Fields(s.Fields), r.Values, settings.Request{Area: a.ID, Section: s.ID, Key: r.Key}, false)
}

func (w *window) do(a settings.Area, s settings.Section, r settings.Record, action settings.Action) {
	request := settings.Request{Area: a.ID, Section: s.ID, Key: r.Key, Action: action.ID}
	next := func() {
		if len(action.Fields) == 0 {
			w.apply(request, action.Title, action.Long, nil)
			return
		}
		w.ask(action.Title, action.Title, action.Fields, nil, request, action.Long)
	}
	if action.Confirm == "" {
		next()
		return
	}
	widgets.Confirm(w.app, action.Title, action.Confirm, []string{"Cancel", action.Title}, func(i int) {
		if i == 1 {
			next()
		}
	}, widgets.DefaultButton(0))
}

// ask shows fields and applies what is entered. The form stays until the change
// is made, so that a mistake can be corrected.
func (w *window) ask(title, submit string, fields []settings.Field, values settings.Values, request settings.Request, long bool) {
	f := form.New(fields, values)
	f.SetButtons(submit, "Cancel")
	dialog := widgets.ShowDialog(w.app, title, f)
	dialog.SetWidth(ui.Cells(min(76, max(40, w.app.Size().Width-4))))
	f.OnCancel(dialog.Close)
	f.OnSubmit(func(map[string]any) {
		request.Values = f.Settings()
		// A file is sent as what it holds, read here with the person's rights.
		for _, field := range fields {
			if path := request.Values[field.ID]; field.Kind == settings.File && path != "" {
				text, err := readSmall(path)
				if err != nil {
					f.ShowError(settings.Errorf(field.ID, "%v", err))
					return
				}
				request.Values[field.ID] = text
			}
		}
		if long {
			dialog.Close()
			w.apply(request, title, true, nil)
			return
		}
		f.SubmitButton().SetDisabled(true)
		w.apply(request, title, false, func(err error) bool {
			f.SubmitButton().SetDisabled(false)
			if err == nil {
				dialog.Close()
				return true
			}
			return f.ShowError(err)
		})
	})
	if len(f.Items()) > 0 {
		ui.NodeOf(f.Items()[0].Field()).Focus()
	}
}

// readSmall reads a file no larger than a settings file may be. A path may start
// with ~/ for the home folder.
func readSmall(path string) (string, error) {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, rest)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Size() > settings.MaxFile {
		return "", fmt.Errorf("%s is too large for a settings file", filepath.Base(path))
	}
	text, err := os.ReadFile(path)
	return string(text), err
}

// apply makes a change. handled, which may be nil, hears how it went and reports
// whether it showed an error itself.
func (w *window) apply(request settings.Request, title string, long bool, handled func(error) bool) {
	var progress *form.Progress
	if long {
		progress = form.ShowProgress(w.app, title, "Continue in the background")
	}
	w.status.SetText("Working… ")
	w.background(func(context.Context) func() {
		// Closing the window must not stop a change half way.
		pending, err := w.service.Apply(context.Background(), request, func(text string) {
			if progress != nil {
				progress.Add(text)
			}
		})
		var left time.Duration
		if a, ok := w.service.(rpc.Approvals); ok {
			left, _ = a.Approval(context.Background())
		}
		return func() {
			w.approved = time.Now().Add(left)
			w.marks()
			shown := handled != nil && handled(err)
			var known *settings.Error
			switch {
			case err == nil && long:
				widgets.Notify(w.app, title+": done", widgets.Success)
				progress.Finish(title + ": done")
			case err == nil || shown:
			case errors.As(err, &known) && known.Code == settings.ByHand:
				widgets.Confirm(w.app, "Changed by hand", known.Message+".\n\nReplace it?", []string{"Leave it", "Replace"}, func(i int) {
					if i == 1 {
						request.Replace = true
						w.apply(request, title, long, handled)
					}
				}, widgets.DefaultButton(0))
				return
			default:
				if progress != nil {
					progress.Finish(title + ": stopped")
				}
				widgets.Alert(w.app, title, sentence(err.Error()), nil)
			}
			w.refresh()
			w.settle(pending)
		}
	})
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// settle asks whether a risky change is kept. Without an answer it is reversed.
func (w *window) settle(pending *engine.Pending) {
	if pending == nil || w.waiting {
		return
	}
	if pending.Trial {
		w.settleTrial(pending)
		return
	}
	w.waiting = true
	left := func() int { return max(0, int(time.Until(pending.Until).Round(time.Second).Seconds())) }
	text := func() string {
		return fmt.Sprintf("%s\n\nDoes everything still work? Without an answer this is reversed in %d seconds.", pending.Title, left())
	}
	finish := func(work func(context.Context) error) {
		w.background(func(ctx context.Context) func() {
			err := work(ctx)
			return func() {
				if err != nil {
					widgets.Alert(w.app, "Settings", sentence(err.Error()), nil)
				}
				w.refresh()
			}
		})
	}
	var timer *ui.Timer
	dialog := widgets.Confirm(w.app, "Keep this change?", text(), []string{"Reverse it", "Keep"}, func(i int) {
		w.waiting = false
		timer.Stop()
		if i == 1 {
			finish(w.service.Keep)
		} else {
			finish(func(ctx context.Context) error { return w.service.Undo(ctx, pending.ID, true) })
		}
	}, widgets.PrimaryButton(1))
	timer = w.app.Every(time.Second, func() {
		dialog.SetMessage(text())
		if left() == 0 && w.waiting {
			w.waiting = false
			timer.Stop()
			dialog.Close()
			widgets.Notify(w.app, "Reversed: "+pending.Title, widgets.Warning)
			w.refresh()
		}
	})
}

// history lists the changes; Enter undoes one.
func (w *window) history() {
	w.background(func(ctx context.Context) func() {
		all, _, err := w.service.History(ctx)
		return func() {
			if err != nil {
				widgets.Alert(w.app, "Changes", sentence(err.Error()), nil)
				return
			}
			if len(all) == 0 {
				widgets.Alert(w.app, "Changes", "Nothing was changed yet.", nil)
				return
			}
			t := widgets.NewTable([]widgets.Column{{Title: "When", Width: ui.Cells(16)}, {Title: "Who", Width: ui.Auto()}, {Title: "What", Width: ui.Fill(1)}, {Title: "", Width: ui.Auto()}},
				len(all), func(row, column int) string {
					e := all[row]
					switch column {
					case 0:
						return e.Time.Local().Format("2006-01-02 15:04")
					case 1:
						return e.User
					case 2:
						return e.Title
					}
					switch {
					case e.Undone:
						return "undone"
					case e.Undo == nil:
						return "final"
					}
					return ""
				})
			size := w.app.Size()
			t.SetWidth(ui.Cells(min(110, max(40, size.Width-8))))
			t.SetHeight(ui.Cells(min(len(all)+1, max(5, size.Height-10))))
			dialog := widgets.ShowDialog(w.app, "Changes: Enter undoes one", t, widgets.NewButton("Close", nil))
			t.OnActivate(func(i int) {
				if e := all[i]; e.Undo != nil && !e.Undone {
					widgets.Confirm(w.app, "Undo", "Undo this change?\n\n"+e.Title, []string{"Cancel", "Undo"}, func(choice int) {
						if choice == 1 {
							dialog.Close()
							w.undo(e.ID, false)
						}
					}, widgets.PrimaryButton(1))
				}
			})
			t.Focus()
		}
	})
}

func (w *window) undo(id int, replace bool) {
	w.background(func(context.Context) func() {
		err := w.service.Undo(context.Background(), id, replace)
		return func() {
			var known *settings.Error
			if errors.As(err, &known) && known.Code == settings.ByHand && !replace {
				widgets.Confirm(w.app, "Undo", sentence(known.Message)+"\n\nUndo it anyway?", []string{"Cancel", "Undo"}, func(i int) {
					if i == 1 {
						w.undo(id, true)
					}
				}, widgets.DefaultButton(0))
				return
			}
			if err != nil {
				widgets.Alert(w.app, "Undo", sentence(err.Error()), nil)
			} else {
				widgets.Notify(w.app, "Undone", widgets.Success)
			}
			w.refresh()
		}
	})
}

// askPassword answers the policy service, from a goroutine of its own.
func (w *window) askPassword(ctx context.Context, question string) ([]byte, bool) {
	answer := make(chan []byte, 1)
	var dialog *widgets.Dialog
	w.app.Do(func() {
		input := widgets.NewSecretInput("")
		input.SetWidth(ui.Cells(40))
		send := func() {
			answer <- input.Take()
			dialog.Close()
		}
		input.OnSubmit(send)
		label := widgets.NewLabel("Changing the machine's settings needs an administrator.\n\n" + question + ":")
		label.SetWrap(true)
		dialog = widgets.ShowDialog(w.app, "Approval", ui.Column(label, input))
		dialog.OnCancel(func() { answer <- nil; dialog.Close() })
		input.Focus()
	})
	select {
	case password := <-answer:
		return password, password != nil
	case <-ctx.Done():
		w.app.Do(dialog.Close)
		return nil, false
	}
}

// settleTrial asks what becomes of a change tried for now: kept, undone, or left to go
// back when the session ends.
func (w *window) settleTrial(pending *engine.Pending) {
	w.waiting = true
	text := pending.Title + "\n\nThis is tried for now: it goes back when the session ends, unless you keep it."
	widgets.Confirm(w.app, "Trying a change", text, []string{"Undo", "Later", "Keep"}, func(i int) {
		w.waiting = false
		work := w.service.Keep
		switch i {
		case 0:
			work = func(ctx context.Context) error { return w.service.Undo(ctx, pending.ID, true) }
		case 1:
			return
		}
		w.background(func(ctx context.Context) func() {
			err := work(ctx)
			return func() {
				if err != nil {
					widgets.Alert(w.app, "Settings", sentence(err.Error()), nil)
				}
				w.refresh()
			}
		})
	}, widgets.PrimaryButton(2))
}
