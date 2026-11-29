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
	"context"
	"errors"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/web"
	"code.vikunja.io/api/pkg/web/handler"

	"xorm.io/xorm"
)

var (
	// Also for whatever the auth cannot read: unreadable must look missing.
	ErrNotFound           = errors.New("caldav: not found")
	ErrPreconditionFailed = errors.New("caldav: precondition failed")
	// RFC 4791 §5.3.2.1 CALDAV:no-uid-conflict: objects are addressed by UID,
	// so a body UID other than the object's name cannot be stored there.
	ErrUIDConflict = errors.New("caldav: the body's UID does not match the object")
	// RFC 4791 §5.3.2.1 CALDAV:valid-calendar-object-resource
	ErrMissingUID = errors.New("caldav: the calendar object has no UID")
)

// Preconditions are a write's If-Match and If-None-Match header values.
// Only the first If-Match counts, compared exactly, and If-None-Match only
// as a single "*".
type Preconditions struct {
	IfMatch     []string
	IfNoneMatch []string
}

func (p Preconditions) ifMatches(etag string) bool {
	return len(p.IfMatch) == 0 || p.IfMatch[0] == "*" || p.IfMatch[0] == etag
}

func (p Preconditions) allowCreate() bool {
	return len(p.IfMatch) == 0
}

func (p Preconditions) allowUpdate(etag string) bool {
	return p.ifMatches(etag) && (len(p.IfNoneMatch) != 1 || p.IfNoneMatch[0] != "*")
}

func (p Preconditions) allowDelete(etag string) bool {
	return p.ifMatches(etag)
}

func checkRead(s *xorm.Session, cal Calendar, a web.Auth) error {
	can, err := cal.CanRead(s, a)
	if err != nil {
		return err
	}
	if !can {
		return ErrNotFound
	}
	return nil
}

func findTask(s *xorm.Session, cal Calendar, a web.Auth, uid string) (*models.Task, error) {
	tasks, err := cal.TasksByUIDs(s, a, []string{uid})
	if err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, ErrNotFound
	}
	return tasks[0], nil
}

// CheckRead answers ErrNotFound when the auth cannot read the calendar.
func CheckRead(cal Calendar, a web.Auth) error {
	s := db.NewReadSession()
	defer s.Close()
	return checkRead(s, cal, a)
}

// Access is what an auth that can read a calendar may change in it;
// advertising writes that always fail has clients retry them forever.
type Access struct {
	WriteObjects bool
	SetColor     bool
}

// GetAccess answers ErrNotFound when the auth cannot read the calendar.
func GetAccess(cal Calendar, a web.Auth) (Access, error) {
	s := db.NewReadSession()
	defer s.Close()
	if err := checkRead(s, cal, a); err != nil {
		return Access{}, err
	}
	writeObjects, err := cal.CanWrite(s, a)
	if err != nil {
		return Access{}, err
	}
	setColor, err := cal.CanUpdate(s, a)
	if err != nil {
		return Access{}, err
	}
	return Access{
		WriteObjects: writeObjects,
		SetColor:     setColor,
	}, nil
}

func GetObject(cal Calendar, a web.Auth, uid string) (*models.Task, error) {
	s := db.NewReadSession()
	defer s.Close()
	if err := checkRead(s, cal, a); err != nil {
		return nil, err
	}
	return findTask(s, cal, a, uid)
}

// GetObjects returns the calendar's objects with one of uids.
func GetObjects(cal Calendar, a web.Auth, uids []string) ([]*models.Task, error) {
	s := db.NewReadSession()
	defer s.Close()
	if err := checkRead(s, cal, a); err != nil {
		return nil, err
	}
	return cal.TasksByUIDs(s, a, uids)
}

func ListObjects(cal Calendar, a web.Auth) ([]*models.Task, error) {
	s := db.NewReadSession()
	defer s.Close()
	if err := checkRead(s, cal, a); err != nil {
		return nil, err
	}
	return cal.Tasks(s, a)
}

type PutResult struct {
	Created bool
	ETag    string
}

// PutObject stores parsed as the object uid, the name in the request URL.
func PutObject(ctx context.Context, cal Calendar, a web.Auth, uid string, parsed *ParsedTodo, cond Preconditions) (PutResult, error) {
	if parsed.UID == "" {
		return PutResult{}, ErrMissingUID
	}
	if parsed.UID != uid {
		return PutResult{}, ErrUIDConflict
	}
	return put(ctx, cal, a, parsed, cond)
}

// PutCollectionObject stores parsed under its own UID, minting one if it has
// none: a PUT on the collection URL.
func PutCollectionObject(ctx context.Context, cal Calendar, a web.Auth, parsed *ParsedTodo, cond Preconditions) (PutResult, error) {
	return put(ctx, cal, a, parsed, cond)
}

func put(ctx context.Context, cal Calendar, a web.Auth, parsed *ParsedTodo, cond Preconditions) (PutResult, error) {
	exists := false
	if parsed.UID != "" {
		_, err := GetObject(cal, a, parsed.UID)
		switch {
		case err == nil:
			exists = true
		case !errors.Is(err, ErrNotFound):
			return PutResult{}, err
		}
	}

	if !exists {
		created := newObjectCreate(cal, parsed, cond)
		if err := handler.DoCreate(ctx, created, a); err != nil {
			return PutResult{}, err
		}
		return PutResult{
			Created: true,
			ETag:    TaskETag(created.Task),
		}, nil
	}

	updated := &objectUpdate{
		cal:    cal,
		parsed: parsed,
		cond:   cond,
	}
	if err := handler.DoUpdate(ctx, updated, a); err != nil {
		return PutResult{}, err
	}
	return PutResult{ETag: TaskETag(updated.Task)}, nil
}

func DeleteObject(ctx context.Context, cal Calendar, a web.Auth, uid string, cond Preconditions) error {
	return handler.DoDelete(ctx, &objectDelete{
		cal:  cal,
		uid:  uid,
		cond: cond,
	}, a)
}

// objectCreate is a PUT creating a task in the calendar itself.
type objectCreate struct {
	*models.Task
	cal       Calendar
	cond      Preconditions
	labels    []*models.Label
	relations map[models.RelationKind][]string
}

func newObjectCreate(cal Calendar, parsed *ParsedTodo, cond Preconditions) *objectCreate {
	created := &objectCreate{
		Task:      parsed.Task,
		cal:       cal,
		cond:      cond,
		labels:    parsed.Labels,
		relations: ownedRelations(parsed.Task),
	}
	// Synced after Create, against a task without any.
	created.Labels = nil
	created.RelatedTasks = nil
	created.ProjectID = cal.Project().ID
	return created
}

func (o *objectCreate) CanCreate(s *xorm.Session, a web.Auth) (bool, error) {
	if err := checkRead(s, o.cal, a); err != nil {
		return false, err
	}
	if !o.cond.allowCreate() {
		return false, ErrPreconditionFailed
	}

	// A known UID is a stale href, typically of a task moved elsewhere (#3482):
	// creating would fork it, refusing would strand the client, a miss makes it resync.
	if o.UID != "" {
		existing, err := models.GetTasksByUIDs(s, []string{o.UID}, a)
		if err != nil {
			return false, err
		}
		if len(existing) > 0 {
			return false, ErrNotFound
		}
	}

	return o.cal.CanCreate(s, a)
}

func (o *objectCreate) Create(s *xorm.Session, a web.Auth) (err error) {
	o.Description, err = descriptionToHTML(s, a, "", o.Description)
	if err != nil {
		return err
	}
	if err := o.Task.Create(s, a); err != nil {
		return err
	}
	if err := setLabels(s, a, o.Task, o.labels); err != nil {
		return err
	}
	return o.SetRelatedTasksByUID(s, a, o.relations)
}

// objectUpdate is a PUT replacing an object of the calendar; the task it writes
// to lives in the calendar's project or, for a pseudo calendar, its own.
type objectUpdate struct {
	*models.Task
	cal    Calendar
	parsed *ParsedTodo
	cond   Preconditions
}

func (o *objectUpdate) CanUpdate(s *xorm.Session, a web.Auth) (bool, error) {
	if err := checkRead(s, o.cal, a); err != nil {
		return false, err
	}
	stored, err := findTask(s, o.cal, a, o.parsed.UID)
	if err != nil {
		return false, err
	}
	if !o.cond.allowUpdate(TaskETag(stored)) {
		return false, ErrPreconditionFailed
	}
	o.Task = stored
	return refuseArchived(stored.CanUpdate(s, a))
}

func (o *objectUpdate) Update(s *xorm.Session, a web.Auth) (err error) {
	o.parsed.Description, err = descriptionToHTML(s, a, o.Description, o.parsed.Description)
	if err != nil {
		return err
	}
	replaceOwnedFields(o.Task, o.parsed)
	if err := o.Task.Update(s, a); err != nil {
		return err
	}
	if err := setLabels(s, a, o.Task, o.parsed.Labels); err != nil {
		return err
	}
	return o.SetRelatedTasksByUID(s, a, ownedRelations(o.parsed.Task))
}

type objectDelete struct {
	*models.Task
	cal  Calendar
	uid  string
	cond Preconditions
}

func (o *objectDelete) CanDelete(s *xorm.Session, a web.Auth) (bool, error) {
	if err := checkRead(s, o.cal, a); err != nil {
		return false, err
	}
	stored, err := findTask(s, o.cal, a, o.uid)
	if err != nil {
		return false, err
	}
	if !o.cond.allowDelete(TaskETag(stored)) {
		return false, ErrPreconditionFailed
	}
	o.Task = stored
	return refuseArchived(stored.CanDelete(s, a))
}
