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

	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/web"

	"xorm.io/xorm"
)

// Calendar is a CalDAV calendar collection: a project, a saved filter or the
// favorites pseudo project.
type Calendar interface {
	// Project carries what hrefs and properties need: id, title, colour, owner.
	Project() *models.Project
	CanRead(s *xorm.Session, a web.Auth) (bool, error)
	// CanCreate tells whether new tasks can be created in the calendar itself.
	CanCreate(s *xorm.Session, a web.Auth) (bool, error)
	// CanWrite tells whether PUT and DELETE of its objects can succeed at all.
	CanWrite(s *xorm.Session, a web.Auth) (bool, error)
	// TasksByUIDs is the only membership check: a task addressed through a
	// calendar it does not belong to must not be found (GHSA-48ch-p4gq-x46x).
	TasksByUIDs(s *xorm.Session, a web.Auth, uids []string) ([]*models.Task, error)
	Tasks(s *xorm.Session, a web.Auth) ([]*models.Task, error)
}

// LoadCalendar does not check permissions; callers must ask CanRead.
func LoadCalendar(s *xorm.Session, id int64) (Calendar, error) {
	if id == models.FavoritesPseudoProjectID {
		favorites := models.FavoritesPseudoProject
		return &favoritesCalendar{project: &favorites}, nil
	}

	if filterID := models.GetSavedFilterIDFromProjectID(id); filterID > 0 {
		filter, err := models.GetSavedFilterSimpleByID(s, filterID)
		if err != nil {
			return nil, err
		}
		return &savedFilterCalendar{
			filter:  filter,
			project: filter.ToProject(),
		}, nil
	}

	project, err := models.GetProjectSimpleByID(s, id)
	if err != nil {
		return nil, err
	}
	return &projectCalendar{project: project}, nil
}

// The models report archival as an error next to false; to CalDAV it is a plain refusal.
func refuseArchived(can bool, err error) (bool, error) {
	if models.IsErrProjectIsArchived(err) {
		return false, nil
	}
	return can, err
}

type projectCalendar struct {
	project *models.Project
}

func (c *projectCalendar) Project() *models.Project { return c.project }

func (c *projectCalendar) CanRead(s *xorm.Session, a web.Auth) (bool, error) {
	can, _, err := (&models.Project{ID: c.project.ID}).CanRead(s, a)
	return can, err
}

func (c *projectCalendar) CanCreate(s *xorm.Session, a web.Auth) (bool, error) {
	return refuseArchived((&models.Task{ProjectID: c.project.ID}).CanCreate(s, a))
}

func (c *projectCalendar) CanWrite(s *xorm.Session, a web.Auth) (bool, error) {
	return c.CanCreate(s, a)
}

func (c *projectCalendar) TasksByUIDs(s *xorm.Session, a web.Auth, uids []string) ([]*models.Task, error) {
	tasks, err := models.GetTasksByUIDs(s, uids, a)
	if err != nil {
		return nil, err
	}
	members := make([]*models.Task, 0, len(tasks))
	for _, task := range tasks {
		if task.ProjectID == c.project.ID {
			members = append(members, task)
		}
	}
	return members, nil
}

func (c *projectCalendar) Tasks(s *xorm.Session, a web.Auth) ([]*models.Task, error) {
	return collectionTasks(s, a, c.project.ID)
}

// Its tasks live in other projects, which decide every write to them.
type savedFilterCalendar struct {
	filter  *models.SavedFilter
	project *models.Project
}

func (c *savedFilterCalendar) Project() *models.Project { return c.project }

func (c *savedFilterCalendar) CanRead(s *xorm.Session, a web.Auth) (bool, error) {
	can, _, err := (&models.SavedFilter{ID: c.filter.ID}).CanRead(s, a)
	return can, err
}

func (c *savedFilterCalendar) CanCreate(*xorm.Session, web.Auth) (bool, error) {
	return false, nil
}

func (c *savedFilterCalendar) CanWrite(*xorm.Session, web.Auth) (bool, error) {
	return true, nil
}

func (c *savedFilterCalendar) TasksByUIDs(s *xorm.Session, a web.Auth, uids []string) ([]*models.Task, error) {
	return (&models.TaskCollection{ProjectID: c.project.ID}).TasksByUIDs(s, a, uids)
}

func (c *savedFilterCalendar) Tasks(s *xorm.Session, a web.Auth) ([]*models.Task, error) {
	return collectionTasks(s, a, c.project.ID)
}

// Like a saved filter, its tasks live in other projects.
type favoritesCalendar struct {
	project *models.Project
}

func (c *favoritesCalendar) Project() *models.Project { return c.project }

func (c *favoritesCalendar) CanRead(s *xorm.Session, a web.Auth) (bool, error) {
	can, _, err := (&models.Project{ID: models.FavoritesPseudoProjectID}).CanRead(s, a)
	return can, err
}

func (c *favoritesCalendar) CanCreate(*xorm.Session, web.Auth) (bool, error) {
	return false, nil
}

func (c *favoritesCalendar) CanWrite(*xorm.Session, web.Auth) (bool, error) {
	return true, nil
}

func (c *favoritesCalendar) TasksByUIDs(s *xorm.Session, a web.Auth, uids []string) ([]*models.Task, error) {
	return (&models.TaskCollection{ProjectID: models.FavoritesPseudoProjectID}).TasksByUIDs(s, a, uids)
}

func (c *favoritesCalendar) Tasks(s *xorm.Session, a web.Auth) ([]*models.Task, error) {
	return collectionTasks(s, a, models.FavoritesPseudoProjectID)
}

func collectionTasks(s *xorm.Session, a web.Auth, projectID int64) ([]*models.Task, error) {
	tc := &models.TaskCollection{ProjectID: projectID}
	tc.SetForceFlatTasks()
	result, _, _, err := tc.ReadAll(s, a, "", 0, -1)
	if err != nil {
		return nil, err
	}
	tasks, ok := result.([]*models.Task)
	if !ok {
		return nil, fmt.Errorf("unexpected task collection result type %T", result)
	}
	return tasks, nil
}
