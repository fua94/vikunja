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
	"strconv"
	"testing"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

// Tasks 40-46 in the fixtures are the only ones with a caldav uid and the only ones
// due after 2023-01-01; they belong to user 15's projects 36 and 38.
const caldavFilterMatchingTasks = `due_date > '2023-01-01T00:00:00+00:00'`

var caldavFilterUser = &user.User{ID: 15, Username: "user15"}
var caldavOtherUser = &user.User{ID: 1, Username: "user1"}

// Goes through the model instead of a raw insert, which would skip the default views TaskCollection.ReadAll branches on.
func createSavedFilter(t *testing.T, u *user.User, filter string) int64 {
	t.Helper()

	s := db.NewSession()
	defer s.Close()

	sf := &models.SavedFilter{
		Title:   "caldav test filter",
		Filters: &models.TaskCollection{Filter: filter},
	}
	require.NoError(t, sf.Create(s, u))
	require.NoError(t, s.Commit())

	pseudoID := -sf.ID - 1
	require.Equal(t, sf.ID, models.GetSavedFilterIDFromProjectID(pseudoID))
	return pseudoID
}

func storageFor(t *testing.T, u *user.User, projectID int64) *VikunjaCaldavProjectStorage {
	t.Helper()

	calendar, err := loadCalendar(strconv.FormatInt(projectID, 10))
	require.NoError(t, err)
	return newStorage(u, collectionTarget{calendar: calendar})
}

func projectPath(projectID int64) string {
	return ProjectBasePath + "/" + strconv.FormatInt(projectID, 10) + "/"
}

func archiveProject(t *testing.T, projectID int64) {
	t.Helper()

	s := db.NewSession()
	defer s.Close()

	_, err := s.Where(builder.Eq{"id": projectID}).
		Cols("is_archived").
		Update(&models.Project{IsArchived: true})
	require.NoError(t, err)
	require.NoError(t, s.Commit())
}
