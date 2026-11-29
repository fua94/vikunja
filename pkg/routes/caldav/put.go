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
	"io"
	"net/http"
	"strings"

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/labstack/echo/v5"
)

func servePut(c *echo.Context, u *user.User, t target) error {
	var calendar caldavpkg.Calendar
	switch t := t.(type) {
	case entryTarget, principalTarget, homeSetTarget:
		return methodNotAllowed(c, u, t)
	case collectionTarget:
		calendar = t.calendar
	case taskTarget:
		calendar = t.collection.calendar
	default:
		return writeError(c, fmt.Errorf("unhandled caldav target %T", t))
	}

	body, err := readCalendarBody(c, u, calendar)
	if err != nil {
		return writeError(c, err)
	}

	var result caldavpkg.PutResult
	conditions := preconditionsOf(c.Request().Header)
	if t, isTask := t.(taskTarget); isTask {
		parsed, _, err := caldavpkg.ParseTaskFromVTODO(body)
		if err != nil {
			// Pinned: caldav-go refused anything but a VTODO with 403.
			return writeError(c, fmt.Errorf("%w: %w", errForbidden, err))
		}
		result, err = caldavpkg.PutObject(c.Request().Context(), calendar, u, t.uid, parsed, conditions)
		if err != nil {
			return writeError(c, err)
		}
	} else {
		// Deliberate legacy support: the body's UID names the object.
		if !strings.HasPrefix(body, "BEGIN:VCALENDAR") {
			return c.NoContent(http.StatusPreconditionFailed)
		}
		parsed, _, err := caldavpkg.ParseTaskFromVTODO(body)
		if err != nil {
			return writeError(c, models.ErrInvalidData{Message: "Invalid task"})
		}
		result, err = caldavpkg.PutCollectionObject(c.Request().Context(), calendar, u, parsed, conditions)
		if err != nil {
			return writeError(c, err)
		}
	}

	c.Response().Header().Set("ETag", result.ETag)
	if result.Created {
		return c.NoContent(http.StatusCreated)
	}
	return c.NoContent(http.StatusNoContent)
}

// readCalendarBody decides access before it looks at the body, in a session it
// closes again: a bad body must not turn a 404 into a 400 or 413, and no
// connection may be held while the client sends it.
func readCalendarBody(c *echo.Context, u *user.User, calendar caldavpkg.Calendar) (string, error) {
	if err := caldavpkg.CheckRead(calendar, u); err != nil {
		return "", err
	}

	body, err := io.ReadAll(io.LimitReader(c.Request().Body, caldavpkg.MaxVCalendarSize+1))
	if err != nil {
		return "", fmt.Errorf("%w: %w", errMalformedBody, err)
	}
	logRequest(c.Request().Header, body)
	if err := caldavpkg.CheckVCalendarLimits(string(body)); err != nil {
		return "", err
	}
	return string(body), nil
}
