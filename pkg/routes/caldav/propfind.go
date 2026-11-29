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
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/user"

	"github.com/labstack/echo/v5"
)

const maxPropfindProperties = 200

// propfindRequest is what a PROPFIND body asks for (RFC 4918 §9.1).
type propfindRequest interface{ isPropfindRequest() }

// propRequest names the properties to answer, without duplicates.
type propRequest struct{ names []xml.Name }

// allPropRequest is <allprop/> or an empty body; include names properties allprop leaves out.
type allPropRequest struct{ include []xml.Name }

type propNameRequest struct{}

func (propRequest) isPropfindRequest()     {}
func (allPropRequest) isPropfindRequest()  {}
func (propNameRequest) isPropfindRequest() {}

func parsePropfind(body string) (propfindRequest, error) {
	var props propCollector
	err := walkXML(body, func(path []xml.Name, tok xml.Token) error {
		if t, isStart := tok.(xml.StartElement); isStart {
			return props.visit(path, t)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return props.request(), nil
}

// walkXML calls visit for every token inside the root element, with the open elements
// enclosing it, root first. An empty body visits nothing.
func walkXML(body string, visit func(path []xml.Name, tok xml.Token) error) error {
	d := xml.NewDecoder(strings.NewReader(body))
	var path []xml.Name
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) && len(path) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", errMalformedBody, err)
		}
		switch t := tok.(type) {
		case xml.CharData:
			if len(path) == 0 {
				if len(bytes.TrimSpace(t)) > 0 {
					return fmt.Errorf("%w: text outside the root element", errMalformedBody)
				}
				continue
			}
			if err := visit(path, t); err != nil {
				return err
			}
		case xml.StartElement:
			if err := visit(path, t); err != nil {
				return err
			}
			path = append(path, t.Name)
		case xml.EndElement:
			path = path[:len(path)-1]
			if len(path) == 0 {
				return nil
			}
			if err := visit(path, t); err != nil {
				return err
			}
		}
	}
}

// propCollector collects what the DAV:prop, DAV:allprop, DAV:include and DAV:propname
// children of a request's root ask for.
type propCollector struct {
	named, include       []xml.Name
	sawProp, sawPropName bool
	seen                 map[xml.Name]struct{}
}

func (p *propCollector) visit(path []xml.Name, t xml.StartElement) error {
	if len(path) == 1 && t.Name.Space == nsDAV {
		switch t.Name.Local {
		case "prop":
			p.sawProp = true
		case "propname":
			p.sawPropName = true
		}
	}
	if len(path) != 2 || path[1].Space != nsDAV || (path[1].Local != "prop" && path[1].Local != "include") {
		return nil
	}
	if _, dup := p.seen[t.Name]; dup {
		return nil
	}
	if len(p.seen) == maxPropfindProperties {
		return fmt.Errorf("%w: more than %d properties", errMalformedBody, maxPropfindProperties)
	}
	if p.seen == nil {
		p.seen = map[xml.Name]struct{}{}
	}
	p.seen[t.Name] = struct{}{}
	if path[1].Local == "prop" {
		p.named = append(p.named, t.Name)
	} else {
		p.include = append(p.include, t.Name)
	}
	return nil
}

func (p *propCollector) request() propfindRequest {
	switch {
	case p.sawProp:
		return propRequest{names: p.named}
	case p.sawPropName:
		return propNameRequest{}
	}
	return allPropRequest{include: p.include}
}

func servePropfind[T target](c *echo.Context, u *user.User, t T) error {
	body, err := readBody(c, u, t, maxPropRequestBodySize)
	if err != nil {
		return writeError(c, err)
	}
	req, err := parsePropfind(string(body))
	if err != nil {
		return writeError(c, err)
	}

	// Pinned: anything but 1, including infinity, is Depth 0.
	resources, err := propfindResources(u, t, c.Request().Header.Get("Depth") == "1")
	if err != nil {
		return writeError(c, err)
	}

	ctx := propContext{principal: principalPathForUser(u.Username)}
	ms := multistatus{
		responses: make([]msResponse, len(resources)),
		minimal:   prefersMinimal(c.Request().Header),
	}
	for i, r := range resources {
		ms.responses[i] = r.answer(ctx, req)
	}
	return writeMultistatus(c, ms)
}

func propfindResources(u *user.User, t target, deep bool) ([]davResource, error) {
	switch t := t.(type) {
	case entryTarget:
		return []davResource{&entryResource{href: DavBasePath + "/"}}, nil
	case principalTarget:
		return []davResource{&principalResource{href: t.href}}, nil
	case homeSetTarget:
		home := &homeSetResource{href: ProjectBasePath}
		if !deep {
			return []davResource{home}, nil
		}
		calendars, err := caldavpkg.ListCalendars(u)
		if err != nil {
			return nil, err
		}
		resources := make([]davResource, 0, len(calendars)+1)
		resources = append(resources, home)
		for _, info := range calendars {
			resources = append(resources, newCollectionResource(info))
		}
		return resources, nil
	case collectionTarget:
		info, err := caldavpkg.GetCalendar(t.calendar, u)
		if err != nil {
			return nil, err
		}
		resources := []davResource{newCollectionResource(info)}
		if !deep {
			return resources, nil
		}
		tasks, err := caldavpkg.ListObjects(t.calendar, u)
		if err != nil {
			return nil, err
		}
		projectID := t.calendar.Project().ID
		emitted := make(map[string]bool, len(tasks))
		for _, task := range tasks {
			// tasks.uid has no unique index, so two same-UID tasks would map to one href.
			href := taskURL(projectID, task)
			if emitted[href] {
				continue
			}
			emitted[href] = true
			resources = append(resources, &taskResource{
				href:  href,
				task:  task,
				owner: info.Owner,
			})
		}
		return resources, nil
	case taskTarget:
		resource, err := objectResource(u, t)
		if err != nil {
			return nil, err
		}
		// A task has no members, so Depth: 1 answers like Depth: 0.
		return []davResource{resource}, nil
	}
	return nil, fmt.Errorf("unhandled caldav target %T", t)
}

func objectResource(u *user.User, t taskTarget) (*taskResource, error) {
	calendar := t.collection.calendar
	info, err := caldavpkg.GetCalendar(calendar, u)
	if err != nil {
		return nil, err
	}
	task, err := caldavpkg.GetObject(calendar, u, t.uid)
	if err != nil {
		return nil, err
	}
	return &taskResource{
		href:  taskURL(calendar.Project().ID, task),
		task:  task,
		owner: info.Owner,
	}, nil
}
