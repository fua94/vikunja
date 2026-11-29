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
	"fmt"
	"net/http"
	"strings"
	"time"

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/user"

	"github.com/labstack/echo/v5"
)

const (
	contentTypeCollection = "text/calendar"
	contentTypeTask       = "text/calendar; component=vcalendar"
)

func serveGet(c *echo.Context, u *user.User, t target) error {
	switch t := t.(type) {
	case entryTarget, principalTarget:
		// Pinned: caldav-go answers these as an empty calendar object.
		return writeCalendar(c, contentTypeTask, "", time.Time{}, "")
	case homeSetTarget:
		return methodNotAllowed(c, u, t)
	case collectionTarget:
		return getCollection(c, u, t.calendar)
	case taskTarget:
		return getTask(c, u, t)
	}
	return writeError(c, fmt.Errorf("unhandled caldav target %T", t))
}

func getCollection(c *echo.Context, u *user.User, calendar caldavpkg.Calendar) error {
	info, err := caldavpkg.GetCalendar(calendar, u)
	if err != nil {
		return writeError(c, err)
	}
	project := calendar.Project()
	if answered, err := writeValidators(c, contentTypeCollection, info.ETag, project.Updated); answered {
		return err
	}

	tasks, err := caldavpkg.ListObjects(calendar, u)
	if err != nil {
		return writeError(c, err)
	}
	// Pinned: a collection without tasks answers an empty body, not an empty calendar.
	var body string
	if len(tasks) > 0 {
		body = caldavpkg.RenderCalendar(project, tasks)
	}
	return c.Blob(http.StatusOK, contentTypeCollection, []byte(body))
}

func getTask(c *echo.Context, u *user.User, t taskTarget) error {
	task, err := caldavpkg.GetObject(t.collection.calendar, u, t.uid)
	if err != nil {
		return writeError(c, err)
	}
	return writeCalendar(c, contentTypeTask, caldavpkg.TaskETag(task), task.Updated, caldavpkg.RenderTask(task))
}

func writeCalendar(c *echo.Context, contentType, etag string, modified time.Time, body string) error {
	if answered, err := writeValidators(c, contentType, etag, modified); answered {
		return err
	}
	return c.Blob(http.StatusOK, contentType, []byte(body))
}

// writeValidators answers a conditional GET and a HEAD without the body.
func writeValidators(c *echo.Context, contentType, etag string, modified time.Time) (answered bool, err error) {
	h := c.Response().Header()
	h.Set("ETag", etag)
	if etag != "" && notModified(c.Request().Header, etag) {
		return true, c.NoContent(http.StatusNotModified)
	}
	h.Set("Last-Modified", lastModified(modified))
	if c.Request().Method == http.MethodHead {
		h.Set("Content-Type", contentType)
		return true, c.NoContent(http.StatusOK)
	}
	return false, nil
}

// RFC 9110 §13.1.2: weak comparison over the whole list.
func notModified(h http.Header, etag string) bool {
	for _, value := range h.Values("If-None-Match") {
		for _, candidate := range strings.Split(value, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || strings.TrimPrefix(candidate, "W/") == strings.TrimPrefix(etag, "W/") {
				return true
			}
		}
	}
	return false
}

// http.TimeFormat always says GMT, whatever location the time is in.
func lastModified(t time.Time) string {
	return t.UTC().Format(http.TimeFormat)
}
