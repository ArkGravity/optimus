package usergroup

import "time"

// Summary is one user group in the list, with its live member count.
type Summary struct {
	ID          uint64    `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	MemberCount int64     `json:"member_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Member is the minimal user shape shown in a group.
type Member struct {
	ID          uint64 `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type Detail struct {
	Summary
	Members []Member `json:"members"`
}

type CreateRequest struct {
	Code        string `json:"code"        binding:"required,min=2,max=64"`
	Name        string `json:"name"        binding:"required,max=128"`
	Description string `json:"description" binding:"max=512"`
}

type UpdateRequest struct {
	Name        *string `json:"name"        binding:"omitempty,min=1,max=128"`
	Description *string `json:"description" binding:"omitempty,max=512"`
}

// SetMembersRequest replaces the group's member set; an empty list clears it.
type SetMembersRequest struct {
	UserIDs []uint64 `json:"user_ids" binding:"required,max=1000"`
}
