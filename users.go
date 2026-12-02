package main

import (
	"net/http"
	"time"
)

// UserRow là một dòng trong danh sách tài khoản (màn hình quản trị).
type UserRow struct {
	User
	IsActive    bool       `json:"is_active"`
	LastLoginAt *time.Time `json:"last_login_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

// GET /api/users: danh sách tài khoản, chỉ admin trở lên (bọc bởi requireRole).
func (a *API) usersList(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(),
		`SELECT id, username, full_name, role, extension, is_active, last_login_at, created_at
		 FROM users ORDER BY id`)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()

	list := []UserRow{}
	for rows.Next() {
		var u UserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.FullName, &u.Role, &u.Extension,
			&u.IsActive, &u.LastLoginAt, &u.CreatedAt); err != nil {
			writeErr(w, err)
			return
		}
		list = append(list, u)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}
