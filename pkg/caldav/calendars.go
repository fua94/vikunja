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

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"
	"code.vikunja.io/api/pkg/web"

	"xorm.io/xorm"
)

// CalendarInfo is what a calendar's properties need beyond its project.
type CalendarInfo struct {
	Calendar Calendar
	// nil when the owning user no longer exists
	Owner *user.User
	// The ctag and sync-token derive from it.
	ETag string
}

// GetCalendar describes cal without loading its tasks.
func GetCalendar(cal Calendar, a web.Auth) (*CalendarInfo, error) {
	s := db.NewReadSession()
	defer s.Close()
	if err := checkRead(s, cal, a); err != nil {
		return nil, err
	}
	return describe(s, cal, a)
}

// ListCalendars describes every calendar a can read.
func ListCalendars(a web.Auth) ([]*CalendarInfo, error) {
	s := db.NewReadSession()
	defer s.Close()

	result, _, _, err := (&models.Project{}).ReadAll(s, a, "", 0, 0)
	if err != nil {
		return nil, err
	}
	projects, ok := result.([]*models.Project)
	if !ok {
		return nil, fmt.Errorf("unexpected project result type %T", result)
	}

	infos := make([]*CalendarInfo, 0, len(projects))
	for _, p := range projects {
		info, err := describe(s, calendarOf(p), a)
		if err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	return infos, nil
}

func describe(s *xorm.Session, cal Calendar, a web.Auth) (*CalendarInfo, error) {
	owner, err := cal.Owner(s, a)
	if err != nil {
		return nil, err
	}
	updated, err := cal.TasksUpdated(s, a)
	if err != nil {
		return nil, err
	}
	return &CalendarInfo{
		Calendar: cal,
		Owner:    owner,
		ETag:     CalendarETag(cal.Project(), updated),
	}, nil
}
