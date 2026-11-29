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
	"reflect"

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/log"
	"code.vikunja.io/api/pkg/user"
	"github.com/labstack/echo/v5"
)

func getBasicAuthUserFromContext(c *echo.Context) (*user.User, error) {
	u, is := c.Get("userBasicAuth").(*user.User)
	if !is {
		return &user.User{}, fmt.Errorf("user is not user element, is %s", reflect.TypeOf(c.Get("userBasicAuth")))
	}
	return u, nil
}

// Each handler serves one method on one kind of resource. The router sends the
// methods a resource lacks to its MethodNotAllowed, so BasicAuth runs for them too.
var (
	EntryOptions          = handle(resolveEntry, serveOptions)
	EntryGet              = handle(resolveEntry, getEmptyCalendar)
	EntryPropfind         = handle(resolveEntry, servePropfind)
	EntryMethodNotAllowed = handle(resolveEntry, methodNotAllowed)

	PrincipalOptions          = handle(resolvePrincipal, serveOptions)
	PrincipalGet              = handle(resolvePrincipal, getEmptyCalendar)
	PrincipalPropfind         = handle(resolvePrincipal, servePropfind)
	PrincipalMethodNotAllowed = handle(resolvePrincipal, methodNotAllowed)

	HomeSetOptions          = handle(resolveHomeSet, serveOptions)
	HomeSetPropfind         = handle(resolveHomeSet, servePropfind)
	HomeSetMethodNotAllowed = handle(resolveHomeSet, methodNotAllowed)

	CollectionOptions          = handle(resolveCollection, serveOptions)
	CollectionGet              = handle(resolveCollection, getCollection)
	CollectionPut              = handle(resolveCollection, putCollection)
	CollectionPropfind         = handle(resolveCollection, servePropfind)
	CollectionPropPatch        = handle(resolveCollection, propPatchCollection)
	CollectionReport           = handle(resolveCollection, reportCollection)
	CollectionMethodNotAllowed = handle(resolveCollection, methodNotAllowed)

	TaskOptions          = handle(resolveTask, serveOptions)
	TaskGet              = handle(resolveTask, getTask)
	TaskPut              = handle(resolveTask, putTask)
	TaskDelete           = handle(resolveTask, deleteTask)
	TaskPropfind         = handle(resolveTask, servePropfind)
	TaskPropPatch        = handle(resolveTask, propPatchTask)
	TaskReport           = handle(resolveTask, reportTask)
	TaskMethodNotAllowed = handle(resolveTask, methodNotAllowed)
)

func handle[T target](resolve func(*echo.Context, *user.User) (T, error), serve func(*echo.Context, *user.User, T) error) echo.HandlerFunc {
	return func(c *echo.Context) error {
		u, err := getBasicAuthUserFromContext(c)
		if err != nil {
			return writeError(c, err)
		}
		t, err := resolve(c, u)
		if err != nil {
			return writeError(c, err)
		}
		return serve(c, u, t)
	}
}

// readBody decides access before it looks at the body, in a session it closes
// again: a bad or oversized body must not turn a 404 into a 400 or 413, and no
// connection may be held while the client sends it.
func readBody(c *echo.Context, u *user.User, t target, limit int) ([]byte, error) {
	if calendar := targetCalendar(t); calendar != nil {
		if err := caldavpkg.CheckRead(calendar, u); err != nil {
			return nil, err
		}
	}

	body, err := io.ReadAll(io.LimitReader(c.Request().Body, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errMalformedBody, err)
	}
	logRequest(c.Request().Header, body)
	if len(body) > limit {
		return nil, errBodyTooLarge
	}
	return body, nil
}

const maxLoggedBodySize = 4096

func logRequest(header http.Header, body []byte) {
	if len(body) > maxLoggedBodySize {
		body = body[:maxLoggedBodySize]
	}
	log.Debugf("[CALDAV] Request Body: %s", body)
	log.Debugf("[CALDAV] Request Headers: %v", log.SafeHeaders(header))
}
