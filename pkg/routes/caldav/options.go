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

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/user"

	"github.com/labstack/echo/v5"
)

const (
	davCompliance  = "1, 3, calendar-access"
	allowReadWrite = "GET, HEAD, PUT, DELETE, OPTIONS, PROPFIND, REPORT"
	allowReadOnly  = "GET, HEAD, OPTIONS, PROPFIND, REPORT"
	// Entry, principal and home set hold no calendar data to report on.
	allowEntry   = "GET, HEAD, OPTIONS, PROPFIND"
	allowHomeSet = "OPTIONS, PROPFIND"
)

func serveOptions(c *echo.Context, u *user.User, t target) error {
	allow, err := allowed(u, t)
	if err != nil {
		return writeError(c, err)
	}

	c.Response().Header().Set("DAV", davCompliance)
	c.Response().Header().Set("Allow", allow)
	return c.NoContent(http.StatusOK)
}

func allowed(u *user.User, t target) (string, error) {
	switch t := t.(type) {
	case entryTarget, principalTarget:
		return allowEntry, nil
	case homeSetTarget:
		return allowHomeSet, nil
	case collectionTarget:
		return calendarAllow(u, t.calendar)
	case taskTarget:
		return calendarAllow(u, t.collection.calendar)
	}
	return "", fmt.Errorf("unhandled caldav target %T", t)
}

func calendarAllow(u *user.User, calendar caldavpkg.Calendar) (string, error) {
	access, err := caldavpkg.GetAccess(calendar, u)
	if err != nil {
		return "", err
	}
	if access.WriteObjects {
		return allowReadWrite, nil
	}
	return allowReadOnly, nil
}

func methodNotAllowed(c *echo.Context, u *user.User, t target) error {
	allow, err := allowed(u, t)
	if err != nil {
		return writeError(c, err)
	}
	c.Response().Header().Set("Allow", allow)
	return c.NoContent(http.StatusMethodNotAllowed)
}
