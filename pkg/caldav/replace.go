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
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/richtext"
	"code.vikunja.io/api/pkg/web"

	"xorm.io/xorm"
)

// replaceOwnedFields gives stored the parsed value of every field the VTODO
// renderer writes and the parser reads back, absent ones included: a PUT
// replaces the representation. Everything else stays as stored. RRULE is
// rendered but never parsed, so recurrence stays server-owned. A property the
// parser could not read keeps its stored value rather than being cleared.
func replaceOwnedFields(stored *models.Task, parsed *ParsedTodo) {
	stored.Title = parsed.Title
	stored.Description = parsed.Description
	stored.Done = parsed.Done
	stored.Priority = parsed.Priority
	if !parsed.unreadable.due {
		stored.DueDate = parsed.DueDate
	}
	if !parsed.unreadable.start {
		stored.StartDate = parsed.StartDate
	}
	if !parsed.unreadable.end {
		stored.EndDate = parsed.EndDate
	}
	if !parsed.unreadable.color {
		stored.HexColor = parsed.HexColor
	}
	stored.Reminders = parsed.Reminders
}

// ownedRelations maps the parsed RELATED-TO properties to the relation kinds a
// PUT replaces. A parent's CHILD lines only mirror its children's PARENT lines,
// which clients often send alone, so subtasks are replaced only when the body
// names at least one.
func ownedRelations(parsed *models.Task) map[models.RelationKind][]string {
	owned := map[models.RelationKind][]string{
		models.RelationKindParenttask: {},
	}
	for kind, tasks := range parsed.RelatedTasks {
		uids := make([]string, 0, len(tasks))
		for _, task := range tasks {
			uids = append(uids, task.UID)
		}
		owned[kind] = uids
	}
	return owned
}

// CalDAV clients send markdown; an unchanged one keeps the stored HTML verbatim
// so a no-op write neither churns it nor moves Updated.
func descriptionToHTML(s *xorm.Session, a web.Auth, storedHTML, markdown string) (string, error) {
	if !richtext.Changed(storedHTML, markdown) {
		return storedHTML, nil
	}
	return richtext.MarkdownToHTMLWithMentions(s, a, markdown)
}

// setLabels makes the task's labels exactly the given titles, creating a label
// for every title the auth has none for. task.Labels must hold its stored labels.
func setLabels(s *xorm.Session, a web.Auth, task *models.Task, titled []*models.Label) error {
	titles := make([]string, 0, len(titled))
	for _, label := range titled {
		titles = append(titles, label.Title)
	}

	labels := make([]*models.Label, 0, len(titled))
	if len(titles) > 0 {
		// Only labels the auth can see may be attached.
		existing, _, _, err := models.GetLabelsForUser(s, a, titles, 0, 0)
		if err != nil {
			return err
		}
		byTitle := make(map[string]*models.Label, len(existing))
		for _, label := range existing {
			byTitle[label.Title] = &label.Label
		}

		for _, title := range titles {
			label, has := byTitle[title]
			if !has {
				label = &models.Label{Title: title}
				if err := label.Create(s, a); err != nil {
					return err
				}
				byTitle[title] = label
			}
			labels = append(labels, label)
		}
	}

	return task.UpdateTaskLabels(s, a, labels)
}
