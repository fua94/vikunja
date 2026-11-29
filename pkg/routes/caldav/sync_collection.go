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

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/user"
)

// answerSyncCollection answers RFC 6578: changed objects with the requested properties,
// deleted ones as 404, and the token to continue from.
func answerSyncCollection(ctx propContext, u *user.User, calendar caldavpkg.Calendar, req syncCollectionRequest) (multistatus, error) {
	changes, err := caldavpkg.GetChanges(calendar, u, req.token)
	if err != nil {
		return multistatus{}, err
	}

	projectID := calendar.Project().ID
	ms := multistatus{
		syncToken: changes.Calendar.SyncToken(),
		responses: make([]msResponse, 0, len(changes.Changed)+len(changes.Deleted)),
	}
	props := syncProps(req.props)
	for _, task := range changes.Changed {
		resource := &taskResource{
			href:  taskURL(projectID, task),
			task:  task,
			owner: changes.Calendar.Owner,
		}
		ms.responses = append(ms.responses, resource.answer(ctx, props))
	}
	for _, task := range changes.Deleted {
		ms.responses = append(ms.responses, statusResponse{
			href:   taskURL(projectID, task),
			status: http.StatusNotFound,
		})
	}
	return ms, nil
}

// Pinned: allprop and propname in a sync-collection answer no properties at all.
func syncProps(req propfindRequest) propfindRequest {
	if named, ok := req.(propRequest); ok {
		return named
	}
	return propRequest{}
}
