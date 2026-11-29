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

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/labstack/echo/v5"
)

func putTask(c *echo.Context, u *user.User, t taskTarget) error {
	body, err := readCalendarBody(c, u, t)
	if err != nil {
		return writeError(c, err)
	}
	parsed, err := caldavpkg.ParseTaskFromVTODO(body)
	if err != nil {
		// Pinned: anything but a VTODO is refused with 403.
		return writeError(c, fmt.Errorf("%w: %w", errForbidden, err))
	}
	result, err := caldavpkg.PutObject(c.Request().Context(), t.collection.calendar, u, t.uid, parsed, preconditionsOf(c.Request().Header))
	if err != nil {
		return writeError(c, err)
	}
	return writePutResult(c, result)
}

// Deliberate legacy support: the body's UID names the object.
func putCollection(c *echo.Context, u *user.User, t collectionTarget) error {
	body, err := readCalendarBody(c, u, t)
	if err != nil {
		return writeError(c, err)
	}
	if !strings.HasPrefix(body, "BEGIN:VCALENDAR") {
		return c.NoContent(http.StatusPreconditionFailed)
	}
	parsed, err := caldavpkg.ParseTaskFromVTODO(body)
	if err != nil {
		return writeError(c, models.ErrInvalidData{Message: "Invalid task"})
	}
	result, err := caldavpkg.PutCollectionObject(c.Request().Context(), t.calendar, u, parsed, preconditionsOf(c.Request().Header))
	if err != nil {
		return writeError(c, err)
	}
	return writePutResult(c, result)
}

func readCalendarBody(c *echo.Context, u *user.User, t target) (string, error) {
	raw, err := readBody(c, u, t, caldavpkg.MaxVCalendarSize)
	if err != nil {
		return "", err
	}
	body := string(raw)
	return body, caldavpkg.CheckVCalendarLimits(body)
}

func writePutResult(c *echo.Context, result caldavpkg.PutResult) error {
	c.Response().Header().Set("ETag", result.ETag)
	if result.Created {
		return c.NoContent(http.StatusCreated)
	}
	return c.NoContent(http.StatusNoContent)
}
