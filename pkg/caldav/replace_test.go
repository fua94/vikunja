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
	"testing"
	"time"

	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"

	"github.com/stretchr/testify/assert"
)

func TestReplaceOwnedFields(t *testing.T) {
	due := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	stored := &models.Task{
		ID:          40,
		UID:         "uid",
		ProjectID:   36,
		Title:       "Stored",
		Description: "<p>stored</p>",
		Done:        true,
		Priority:    3,
		DueDate:     due,
		StartDate:   due,
		EndDate:     due,
		HexColor:    "ff0000",
		Reminders: []*models.TaskReminder{
			{Reminder: due},
		},
		RepeatAfter: 86400,
		PercentDone: 0.5,
		BucketID:    7,
		Assignees: []*user.User{
			{ID: 15},
		},
		IsFavorite: true,
	}

	replaceOwnedFields(stored, &models.Task{
		UID:   "uid",
		Title: "Parsed",
	})

	assert.Equal(t, &models.Task{
		ID:          40,
		UID:         "uid",
		ProjectID:   36,
		Title:       "Parsed",
		RepeatAfter: 86400,
		PercentDone: 0.5,
		BucketID:    7,
		Assignees: []*user.User{
			{ID: 15},
		},
		IsFavorite: true,
	}, stored)
}

func TestOwnedRelations(t *testing.T) {
	t.Run("without RELATED-TO the parent is cleared and subtasks stay", func(t *testing.T) {
		assert.Equal(t, map[models.RelationKind][]string{
			models.RelationKindParenttask: {},
		}, ownedRelations(&models.Task{}))
	})

	t.Run("CHILD lines replace the subtasks", func(t *testing.T) {
		parsed := &models.Task{
			RelatedTasks: models.RelatedTaskMap{
				models.RelationKindSubtask: {
					{UID: "child-1"},
					{UID: "child-2"},
				},
			},
		}

		assert.Equal(t, map[models.RelationKind][]string{
			models.RelationKindParenttask: {},
			models.RelationKindSubtask: {
				"child-1",
				"child-2",
			},
		}, ownedRelations(parsed))
	})

	t.Run("PARENT lines replace the parent", func(t *testing.T) {
		parsed := &models.Task{
			RelatedTasks: models.RelatedTaskMap{
				models.RelationKindParenttask: {
					{UID: "parent"},
				},
			},
		}

		assert.Equal(t, map[models.RelationKind][]string{
			models.RelationKindParenttask: {"parent"},
		}, ownedRelations(parsed))
	})
}

func TestPreconditions(t *testing.T) {
	const etag = `"40-1700000000"`

	tests := []struct {
		name                string
		conditions          Preconditions
		create, update, del bool
	}{
		{
			name:   "none",
			create: true,
			update: true,
			del:    true,
		},
		{
			name:       "If-Match unquoted",
			conditions: Preconditions{IfMatch: []string{"40-1700000000"}},
		},
		{
			name:       "If-Match list containing the etag",
			conditions: Preconditions{IfMatch: []string{`"stale", ` + etag}},
		},
		{
			name: "If-Match only first value counts",
			conditions: Preconditions{
				IfMatch: []string{
					`"stale"`,
					etag,
				},
			},
		},
		{
			name: "If-Match first value matches",
			conditions: Preconditions{
				IfMatch: []string{
					etag,
					`"stale"`,
				},
			},
			update: true,
			del:    true,
		},
		{
			name:       "If-Match star",
			conditions: Preconditions{IfMatch: []string{"*"}},
			update:     true,
			del:        true,
		},
		{
			name:       "If-None-Match star",
			conditions: Preconditions{IfNoneMatch: []string{"*"}},
			create:     true,
			del:        true,
		},
		{
			name: "If-None-Match star twice",
			conditions: Preconditions{
				IfNoneMatch: []string{
					"*",
					"*",
				},
			},
			create: true,
			update: true,
			del:    true,
		},
		{
			name:       "If-None-Match matching etag",
			conditions: Preconditions{IfNoneMatch: []string{etag}},
			create:     true,
			update:     true,
			del:        true,
		},
		{
			name: "If-Match matching and If-None-Match star",
			conditions: Preconditions{
				IfMatch:     []string{etag},
				IfNoneMatch: []string{"*"},
			},
			del: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.create, tc.conditions.allowCreate(), "create")
			assert.Equal(t, tc.update, tc.conditions.allowUpdate(etag), "update")
			assert.Equal(t, tc.del, tc.conditions.allowDelete(etag), "delete")
		})
	}
}
