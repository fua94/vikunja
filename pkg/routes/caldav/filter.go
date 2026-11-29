// Vikunja is a to-do list application to facilitate your life.
// Copyright 2018-present Vikunja and contributors. All rights reserved.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package caldav

import (
	"encoding/xml"
	"fmt"
	"strings"
	"time"

	caldavpkg "code.vikunja.io/api/pkg/caldav"

	ics "github.com/arran4/golang-ical"
)

const (
	maxFilterElements = 200
	// RFC 4791 §9.9: time-range bounds are UTC date-times.
	timeRangeFormat = "20060102T150405Z"
)

func invalidFilter(format string, args ...any) error {
	return preconditionError{
		precondition: calDAVName("valid-filter"),
		reason:       fmt.Sprintf(format, args...),
	}
}

func unsupportedFilter(format string, args ...any) error {
	return preconditionError{
		precondition: calDAVName("supported-filter"),
		reason:       fmt.Sprintf(format, args...),
	}
}

// calendarFilter is the part of RFC 4791 §9.7 that VTODO clients send: VTODO
// comp-filters in VCALENDAR, holding time-ranges and prop-filters.
type calendarFilter struct {
	// All must match; without any every task does.
	todos []todoFilter
	// Set by a comp-filter asking for a component no object holds, e.g. VEVENT.
	matchesNothing bool
}

type todoFilter struct {
	timeRanges []timeRange
	props      []propFilter
}

// propFilter matches if an instance of the property passes every text-match,
// or with is-not-defined, if none does.
type propFilter struct {
	// Upper case.
	name       string
	notDefined bool
	texts      []textMatch
}

type textMatch struct {
	// Folded once here when foldCase, rather than per candidate.
	value    string
	foldCase bool
	negate   bool
}

// [start, end); a missing bound is the earliest or latest time.
type timeRange struct{ start, end time.Time }

type xmlElement struct {
	name     xml.Name
	attrs    []xml.Attr
	text     strings.Builder
	children []*xmlElement
}

func (e *xmlElement) attr(local string) (string, bool) {
	for _, a := range e.attrs {
		if a.Name.Space == "" && a.Name.Local == local {
			return a.Value, true
		}
	}
	return "", false
}

func (e *xmlElement) String() string {
	name, _ := e.attr("name")
	return fmt.Sprintf("<%s name=%q>", e.name.Local, name)
}

// Elements in other namespaces are extensions and ignored (RFC 4918 §17).
func (e *xmlElement) calDAVChildren() []*xmlElement {
	var children []*xmlElement
	for _, child := range e.children {
		if child.name.Space == nsCalDAV {
			children = append(children, child)
		}
	}
	return children
}

func (e *xmlElement) hasChild(local string) bool {
	for _, child := range e.calDAVChildren() {
		if child.name.Local == local {
			return true
		}
	}
	return false
}

func (e *xmlElement) isCompFilter(component string) bool {
	name, _ := e.attr("name")
	return e.name.Local == "comp-filter" && strings.EqualFold(name, component)
}

func parseFilter(el *xmlElement) (calendarFilter, error) {
	var filter calendarFilter
	for _, calendar := range el.calDAVChildren() {
		if !calendar.isCompFilter("VCALENDAR") {
			return calendarFilter{}, unsupportedFilter("%s in the filter", calendar)
		}
		for _, comp := range calendar.calDAVChildren() {
			if comp.name.Local != "comp-filter" {
				return calendarFilter{}, unsupportedFilter("%s in VCALENDAR", comp)
			}
			// RFC 4791 §9.7.1: every object lacks any component but its VTODO.
			if !comp.isCompFilter("VTODO") {
				if !comp.hasChild("is-not-defined") {
					filter.matchesNothing = true
				}
				continue
			}
			if comp.hasChild("is-not-defined") {
				filter.matchesNothing = true
				continue
			}
			todo, err := parseTodoFilter(comp)
			if err != nil {
				return calendarFilter{}, err
			}
			filter.todos = append(filter.todos, todo)
		}
	}
	return filter, nil
}

func parseTodoFilter(el *xmlElement) (todoFilter, error) {
	var filter todoFilter
	for _, child := range el.calDAVChildren() {
		switch child.name.Local {
		case "time-range":
			tr, err := parseTimeRange(child)
			if err != nil {
				return todoFilter{}, err
			}
			filter.timeRanges = append(filter.timeRanges, tr)
		case "prop-filter":
			prop, err := parsePropFilter(child)
			if err != nil {
				return todoFilter{}, err
			}
			filter.props = append(filter.props, prop)
		default:
			return todoFilter{}, unsupportedFilter("%s in VTODO", child)
		}
	}
	return filter, nil
}

func parsePropFilter(el *xmlElement) (propFilter, error) {
	name, _ := el.attr("name")
	filter := propFilter{name: strings.ToUpper(name)}
	for _, child := range el.calDAVChildren() {
		switch child.name.Local {
		case "is-not-defined":
			filter.notDefined = true
		case "text-match":
			text, err := parseTextMatch(child)
			if err != nil {
				return propFilter{}, err
			}
			filter.texts = append(filter.texts, text)
		default:
			return propFilter{}, unsupportedFilter("%s in prop-filter %s", child, filter.name)
		}
	}
	return filter, nil
}

func parseTextMatch(el *xmlElement) (textMatch, error) {
	negate, _ := el.attr("negate-condition")
	match := textMatch{
		// Pretty-printed bodies indent the text.
		value:    strings.TrimSpace(el.text.String()),
		foldCase: true,
		negate:   negate == "yes",
	}

	// RFC 4791 §7.5.1: i;ascii-casemap is the default, and these two are required.
	switch collation, _ := el.attr("collation"); collation {
	case "", "i;ascii-casemap":
		match.value = asciiUpper(match.value)
	case "i;octet":
		match.foldCase = false
	default:
		return textMatch{}, preconditionError{
			precondition: calDAVName("supported-collation"),
			reason:       collation,
		}
	}
	return match, nil
}

var latest = time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)

func parseTimeRange(el *xmlElement) (timeRange, error) {
	tr := timeRange{end: latest}
	var err error
	if start, has := el.attr("start"); has {
		if tr.start, err = time.Parse(timeRangeFormat, start); err != nil {
			return timeRange{}, invalidFilter("time-range start %q", start)
		}
	}
	if end, has := el.attr("end"); has {
		if tr.end, err = time.Parse(timeRangeFormat, end); err != nil {
			return timeRange{}, invalidFilter("time-range end %q", end)
		}
	}
	if !tr.end.After(tr.start) {
		return timeRange{}, invalidFilter("time-range ends before it starts")
	}
	return tr, nil
}

func (m textMatch) matchesValue(v string) bool {
	if m.foldCase {
		v = asciiUpper(v)
	}
	return strings.Contains(v, m.value) != m.negate
}

// i;ascii-casemap (RFC 4790 §9.2) folds ASCII letters only.
func asciiUpper(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}, s)
}

// overlaps is the VTODO table of RFC 4791 §9.9, read from the dates the VTODO renders;
// an end after the start stands in for DTSTART plus DURATION, as the PUT parser reads it.
func (r timeRange) overlaps(d caldavpkg.TodoDates) bool {
	if d.Repeats {
		// Not expanded: a series matches every range ending after its first instance, a superset the client narrows down.
		r.start = time.Time{}
	}
	atMost := func(a, b time.Time) bool { return !a.After(b) }
	hasStart, hasDue := !d.Start.IsZero(), !d.Due.IsZero()
	hasCompleted, hasCreated := !d.Completed.IsZero(), !d.Created.IsZero()

	switch {
	case hasStart && !hasDue && d.End.After(d.Start):
		return atMost(r.start, d.End) && (r.end.After(d.Start) || atMost(d.End, r.end))
	case hasStart && hasDue:
		return (r.start.Before(d.Due) || atMost(r.start, d.Start)) && (r.end.After(d.Start) || atMost(d.Due, r.end))
	case hasStart:
		return atMost(r.start, d.Start) && r.end.After(d.Start)
	case hasDue:
		return r.start.Before(d.Due) && atMost(d.Due, r.end)
	case hasCompleted && hasCreated:
		return (atMost(r.start, d.Created) || atMost(r.start, d.Completed)) && (atMost(d.Created, r.end) || atMost(d.Completed, r.end))
	case hasCompleted:
		return atMost(r.start, d.Completed) && atMost(d.Completed, r.end)
	case hasCreated:
		return r.end.After(d.Created)
	}
	return true
}

func (f calendarFilter) matches(r *taskResource) bool {
	if f.matchesNothing {
		return false
	}
	candidate := &queryCandidate{resource: r}
	for _, todo := range f.todos {
		if !todo.matches(candidate) {
			return false
		}
	}
	return true
}

func (f todoFilter) matches(q *queryCandidate) bool {
	dates := caldavpkg.TaskDates(q.resource.task)
	for _, tr := range f.timeRanges {
		if !tr.overlaps(dates) {
			return false
		}
	}
	if len(f.props) == 0 {
		return true
	}

	props, rendered := q.todoProps()
	if !rendered {
		return false
	}
	for _, prop := range f.props {
		if !prop.matches(props) {
			return false
		}
	}
	return true
}

func (f propFilter) matches(props []ics.BaseProperty) bool {
	found := false
	for _, p := range props {
		if strings.EqualFold(p.IANAToken, f.name) && f.matchesValue(p.Value) {
			found = true
			break
		}
	}
	return found != f.notDefined
}

func (f propFilter) matchesValue(v string) bool {
	for _, text := range f.texts {
		if !text.matchesValue(v) {
			return false
		}
	}
	return true
}

// queryCandidate parses the rendered VTODO only once a prop-filter asks for it.
type queryCandidate struct {
	resource *taskResource
	parsed   bool
	// nil if the rendering does not parse.
	props []ics.BaseProperty
}

func (q *queryCandidate) todoProps() ([]ics.BaseProperty, bool) {
	if !q.parsed {
		q.parsed = true
		q.props = parseTodoProps(q.resource.content())
	}
	return q.props, q.props != nil
}

func parseTodoProps(rendered string) []ics.BaseProperty {
	cal, err := ics.ParseCalendar(strings.NewReader(rendered))
	if err != nil || len(cal.Todos()) == 0 {
		return nil
	}
	props := []ics.BaseProperty{}
	for _, p := range cal.Todos()[0].Properties {
		props = append(props, p.BaseProperty)
	}
	return props
}
