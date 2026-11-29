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
	"net/http"
	"strings"

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/labstack/echo/v5"
)

const (
	// A multiget names every task it wants, so it is the largest body a client sends.
	maxReportBodySize = 1 << 20
	maxMultigetHrefs  = 5000
	maxReportElements = 2 * maxMultigetHrefs
	maxReportDepth    = 16
)

var errUnsupportedReport = preconditionError{
	precondition: davName("supported-report"),
	reason:       "unsupported report",
}

type reportRequest interface{ isReportRequest() }

type multigetRequest struct {
	props propfindRequest
	// Without duplicates, in request order.
	hrefs []string
}

type calendarQueryRequest struct {
	props  propfindRequest
	filter calendarFilter
}

type syncCollectionRequest struct {
	props propfindRequest
	token string
}

func (multigetRequest) isReportRequest()       {}
func (calendarQueryRequest) isReportRequest()  {}
func (syncCollectionRequest) isReportRequest() {}

func parseReport(body string) (reportRequest, error) {
	p := reportParser{seenHref: map[string]bool{}}
	if err := walkXML(body, p.visit); err != nil {
		return nil, err
	}

	switch p.root {
	case xml.Name{}:
		return nil, fmt.Errorf("%w: empty body", errMalformedBody)
	case calDAVName("calendar-multiget"):
		return multigetRequest{
			props: p.props.request(),
			hrefs: p.hrefs,
		}, nil
	case calDAVName("calendar-query"):
		// RFC 4791 §9.5: the filter is required.
		if p.filter == nil {
			return nil, fmt.Errorf("%w: calendar-query without a filter", errMalformedBody)
		}
		filter, err := parseFilter(p.filter)
		if err != nil {
			return nil, err
		}
		return calendarQueryRequest{
			props:  p.props.request(),
			filter: filter,
		}, nil
	case davName("sync-collection"):
		return syncCollectionRequest{
			props: p.props.request(),
			token: p.token,
		}, nil
	}
	return nil, errUnsupportedReport
}

type reportParser struct {
	root     xml.Name
	props    propCollector
	hrefs    []string
	seenHref map[string]bool
	token    string
	elements int
	text     *strings.Builder
	// The filter element, and the open elements in it.
	filter         *xmlElement
	filterStack    []*xmlElement
	filterElements int
}

func (p *reportParser) visit(path []xml.Name, tok xml.Token) error {
	switch t := tok.(type) {
	case xml.StartElement:
		return p.start(path, t)
	case xml.CharData:
		if len(p.filterStack) > 0 {
			p.filterStack[len(p.filterStack)-1].text.Write(t)
		}
		if len(path) == 2 && p.text != nil {
			p.text.Write(t)
		}
	case xml.EndElement:
		if len(p.filterStack) > 0 {
			p.filterStack = p.filterStack[:len(p.filterStack)-1]
			return nil
		}
		if len(path) == 1 && p.text != nil {
			return p.endText(t.Name)
		}
	}
	return nil
}

func (p *reportParser) start(path []xml.Name, t xml.StartElement) error {
	if len(path) == 0 {
		p.root = t.Name
		return nil
	}
	p.elements++
	if p.elements > maxReportElements {
		return fmt.Errorf("%w: more than %d elements", errBodyTooLarge, maxReportElements)
	}
	if len(path) >= maxReportDepth {
		return fmt.Errorf("%w: nested deeper than %d elements", errBodyTooLarge, maxReportDepth)
	}
	if len(p.filterStack) > 0 || (len(path) == 1 && t.Name == calDAVName("filter")) {
		return p.openFilterElement(t)
	}
	if len(path) == 1 && (t.Name == davName("href") || t.Name == davName("sync-token")) {
		p.text = &strings.Builder{}
	}
	return p.props.visit(path, t)
}

func (p *reportParser) endText(name xml.Name) error {
	text := p.text.String()
	p.text = nil
	switch name {
	case davName("href"):
		if p.seenHref[text] {
			return nil
		}
		if len(p.hrefs) == maxMultigetHrefs {
			return fmt.Errorf("%w: more than %d hrefs", errBodyTooLarge, maxMultigetHrefs)
		}
		p.seenHref[text] = true
		p.hrefs = append(p.hrefs, text)
	case davName("sync-token"):
		p.token = strings.TrimSpace(text)
	}
	return nil
}

func (p *reportParser) openFilterElement(t xml.StartElement) error {
	p.filterElements++
	if p.filterElements > maxFilterElements {
		return fmt.Errorf("%w: more than %d filter elements", errBodyTooLarge, maxFilterElements)
	}
	el := &xmlElement{
		name:  t.Name,
		attrs: t.Copy().Attr,
	}
	if len(p.filterStack) == 0 {
		if p.filter != nil {
			return invalidFilter("more than one filter")
		}
		p.filter = el
	} else {
		parent := p.filterStack[len(p.filterStack)-1]
		parent.children = append(parent.children, el)
	}
	p.filterStack = append(p.filterStack, el)
	return nil
}

func serveReport(c *echo.Context, u *user.User, t target) error {
	var ms multistatus
	switch t := t.(type) {
	case collectionTarget:
		body, err := readBody(c, u, t, maxReportBodySize)
		if err != nil {
			return writeError(c, err)
		}
		ms, err = reportOnCalendar(u, t.calendar, string(body))
		if err != nil {
			return writeError(c, err)
		}
	case taskTarget:
		// Before the body: a missing object answers 404 whatever the body holds.
		object, err := objectResource(u, t)
		if err != nil {
			return writeError(c, err)
		}
		body, err := readBody(c, u, t, maxReportBodySize)
		if err != nil {
			return writeError(c, err)
		}
		ms, err = reportOnObject(u, object, string(body))
		if err != nil {
			return writeError(c, err)
		}
	default:
		// They hold no calendar data, so no report applies to them.
		return methodNotAllowed(c, u, t)
	}
	ms.minimal = prefersMinimal(c.Request().Header)
	return writeMultistatus(c, ms)
}

func reportOnCalendar(u *user.User, calendar caldavpkg.Calendar, body string) (multistatus, error) {
	req, err := parseReport(body)
	if err != nil {
		return multistatus{}, err
	}
	ctx := propContext{principal: principalPathForUser(u.Username)}
	switch req := req.(type) {
	case multigetRequest:
		return answerMultiget(ctx, u, calendar, req)
	case calendarQueryRequest:
		return answerCalendarQuery(ctx, u, calendar, req)
	case syncCollectionRequest:
		return answerSyncCollection(ctx, u, calendar, req)
	}
	return multistatus{}, fmt.Errorf("unhandled caldav report %T", req)
}

// Pinned: a query or multiget on an object answers the object, whatever the filter or hrefs.
func reportOnObject(u *user.User, object *taskResource, body string) (multistatus, error) {
	req, err := parseReport(body)
	if err != nil {
		return multistatus{}, err
	}
	var props propfindRequest
	switch req := req.(type) {
	case multigetRequest:
		props = req.props
	case calendarQueryRequest:
		props = req.props
	default:
		return multistatus{}, errUnsupportedReport
	}
	ctx := propContext{principal: principalPathForUser(u.Username)}
	return multistatus{responses: []msResponse{object.answer(ctx, props)}}, nil
}

func answerMultiget(ctx propContext, u *user.User, calendar caldavpkg.Calendar, req multigetRequest) (multistatus, error) {
	info, err := caldavpkg.GetCalendar(calendar, u)
	if err != nil {
		return multistatus{}, err
	}

	projectID := calendar.Project().ID
	var uids []string
	for _, href := range req.hrefs {
		if uid, isMember := memberUID(projectID, href); isMember {
			uids = append(uids, uid)
		}
	}
	found := make(map[string]*models.Task, len(uids))
	if len(uids) > 0 {
		tasks, err := caldavpkg.GetObjects(calendar, u, uids)
		if err != nil {
			return multistatus{}, err
		}
		for _, task := range tasks {
			// tasks.uid has no unique index, so two same-UID tasks would map to one href.
			href := taskURL(projectID, task)
			if _, dup := found[href]; !dup {
				found[href] = task
			}
		}
	}

	responses := make([]msResponse, 0, len(req.hrefs))
	for _, href := range req.hrefs {
		task, isFound := found[href]
		if !isFound {
			responses = append(responses, statusResponse{
				href:   href,
				status: http.StatusNotFound,
			})
			continue
		}
		resource := &taskResource{
			href:  href,
			task:  task,
			owner: info.Owner,
		}
		responses = append(responses, resource.answer(ctx, req.props))
	}
	return multistatus{responses: responses}, nil
}

func answerCalendarQuery(ctx propContext, u *user.User, calendar caldavpkg.Calendar, req calendarQueryRequest) (multistatus, error) {
	info, err := caldavpkg.GetCalendar(calendar, u)
	if err != nil {
		return multistatus{}, err
	}
	tasks, err := caldavpkg.ListObjects(calendar, u)
	if err != nil {
		return multistatus{}, err
	}

	projectID := calendar.Project().ID
	var responses []msResponse
	for _, task := range tasks {
		// Pinned: two tasks with the same UID answer under the same href.
		resource := &taskResource{
			href:  taskURL(projectID, task),
			task:  task,
			owner: info.Owner,
		}
		if req.filter.matches(resource) {
			responses = append(responses, resource.answer(ctx, req.props))
		}
	}
	return multistatus{responses: responses}, nil
}
