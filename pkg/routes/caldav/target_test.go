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
	"net/http"
	"net/http/httptest"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resolveFor[T target](t *testing.T, resolve func(*echo.Context, *user.User) (T, error), path string, params echo.PathValues) (T, error) {
	t.Helper()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, path, nil), httptest.NewRecorder())
	if params != nil {
		c.SetPathValues(params)
	}
	return resolve(c, caldavFilterUser)
}

func requireNotFound(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, http.StatusNotFound, errorStatus(err), "got %v", err)
}

func TestResolveTarget(t *testing.T) {
	t.Run("own principal", func(t *testing.T) {
		for path, href := range map[string]string{
			"/dav/principals/user15":  "/dav/principals/user15/",
			"/dav/principals/user15/": "/dav/principals/user15/",
			"/.well-known/caldav":     "/.well-known/caldav",
			"/.well-known/caldav/":    "/.well-known/caldav/",
		} {
			got, err := resolveFor(t, resolvePrincipal, path, nil)
			require.NoError(t, err, path)
			assert.Equal(t, principalTarget{href: href}, got, path)
		}
	})

	t.Run("foreign or nested principal", func(t *testing.T) {
		for _, path := range []string{
			"/dav/principals/user1/",
			"/dav/principals/does-not-exist/",
			"/dav/principals/user15/projects",
			"/dav/principals/",
			"/dav/principals/user15x",
		} {
			_, err := resolveFor(t, resolvePrincipal, path, nil)
			requireNotFound(t, err)
		}
	})

	t.Run("project collection", func(t *testing.T) {
		db.LoadAndAssertFixtures(t)

		got, err := resolveFor(t, resolveCollection, projectPath(36), projectParams(36))
		require.NoError(t, err)
		assert.Equal(t, int64(36), got.calendar.Project().ID)
	})

	t.Run("favorites collection", func(t *testing.T) {
		got, err := resolveFor(t, resolveCollection, projectPath(models.FavoritesPseudoProjectID), projectParams(models.FavoritesPseudoProjectID))
		require.NoError(t, err)
		assert.Equal(t, int64(models.FavoritesPseudoProjectID), got.calendar.Project().ID)
	})

	t.Run("saved filter collection", func(t *testing.T) {
		db.LoadAndAssertFixtures(t)

		got, err := resolveFor(t, resolveCollection, projectPath(-2), projectParams(-2))
		require.NoError(t, err)
		project := got.calendar.Project()
		assert.Equal(t, int64(-2), project.ID)
		assert.Equal(t, "testfilter1", project.Title)
	})

	t.Run("bad collection ids", func(t *testing.T) {
		db.LoadAndAssertFixtures(t)

		for _, id := range []string{
			"abc",
			"-999",
		} {
			params := echo.PathValues{{
				Name:  "project",
				Value: id,
			}}
			_, err := resolveFor(t, resolveCollection, "/dav/projects/"+id, params)
			requireNotFound(t, err)

			_, err = resolveFor(t, resolveTask, "/dav/projects/"+id+"/uid.ics", append(params, echo.PathValue{
				Name:  "task",
				Value: "uid.ics",
			}))
			requireNotFound(t, err)
		}
	})

	t.Run("task", func(t *testing.T) {
		db.LoadAndAssertFixtures(t)

		// The task param is ignored: routers disagree on whether it arrives decoded.
		got, err := resolveFor(t, resolveTask, "/dav/projects/36/uid-caldav-test", taskParams(36, "decoy"))
		require.NoError(t, err)
		assert.Equal(t, "uid-caldav-test", got.uid)
		assert.Equal(t, int64(36), got.collection.calendar.Project().ID)
	})

	t.Run("task in a pseudo collection", func(t *testing.T) {
		got, err := resolveFor(t, resolveTask, "/dav/projects/-1/uid.ics", taskParams(models.FavoritesPseudoProjectID, "uid"))
		require.NoError(t, err)
		assert.Equal(t, int64(models.FavoritesPseudoProjectID), got.collection.calendar.Project().ID)
	})
}
