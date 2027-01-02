// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package model

// User represents a registered user account.
type User struct {
	ID           string
	Username     string
	Email        string
	DisplayName  string
	PasswordHash string
	IsAdmin      bool
	Status       string // "pending_approval", "active", "locked", "deletion_requested"
	TOTPSecret   string // plaintext base32; encrypted at rest by the store
	TOTPEnabled  bool   // false while a secret is only pending confirmation
	// MustChangePassword: the password was chosen by an administrator, and the
	// user has to replace it before a session gives access to anything (FR-182).
	MustChangePassword bool
	// SecondFactorByProvider is not stored with the user: it is set on the user
	// of a web session opened through an external provider whose sign-in the
	// server accepts as a second factor (FR-184).
	SecondFactorByProvider bool
	CreatedAt              string // RFC 3339
	UpdatedAt              string // RFC 3339
}

// HasPassword reports whether the user can sign in with a password. Accounts
// created through an external provider have none until their owner sets one.
func (u *User) HasPassword() bool { return u.PasswordHash != "" }

// HasSecondFactor reports whether the user meets a 2FA requirement: with TOTP,
// or through the provider they signed in with.
func (u *User) HasSecondFactor() bool { return u.TOTPEnabled || u.SecondFactorByProvider }

// User status constants.
const (
	UserStatusPendingApproval   = "pending_approval"
	UserStatusActive            = "active"
	UserStatusLocked            = "locked"
	UserStatusDeletionRequested = "deletion_requested"
)

// Session represents a server-side session.
type Session struct {
	ID        string
	UserID    string
	CSRFToken string
	CreatedAt string
	ExpiresAt string
	IPAddress string
	UserAgent string
	// ViaProvider: opened by a sign-in through the external provider (FR-184).
	ViaProvider bool
	// ConfirmedAt is when the user last confirmed who they are by signing in
	// at the provider again; empty if never in this session.
	ConfirmedAt string
}

// ExternalIdentity connects an account to a person at an external sign-in
// provider (FR-184).
type ExternalIdentity struct {
	ID        string
	UserID    string
	Issuer    string
	Subject   string // plaintext; encrypted at rest by the store
	CreatedAt string
}

// Purposes of an ExternalFlow.
const (
	ExternalFlowLogin    = "login"    // sign in, or sign up if that is open
	ExternalFlowInvite   = "invite"   // accept an invitation
	ExternalFlowConnect  = "connect"  // connect the account of a session
	ExternalFlowConfirm  = "confirm"  // confirm who uses a session
	ExternalFlowRegister = "register" // back from the provider, choosing a username
)

// ExternalFlow is a trip to the external provider under way, or a sign-up
// that waits for the person to choose a username.
type ExternalFlow struct {
	ID             string // SHA-256 of the token in the browser's cookie
	Purpose        string
	UserID         string // connect and confirm only
	SessionKey     string // stored key of the session; connect and confirm only
	InvitationHash string // hash of the invitation's token, if any
	ReturnTo       string
	Payload        string // plaintext; encrypted at rest by the store
	CreatedAt      string
	ExpiresAt      string
}

// LoginChallenge is a pending second login step: the password was accepted
// and the user still has to present a TOTP or recovery code.
type LoginChallenge struct {
	ID        string // SHA-256 of the raw challenge token
	UserID    string
	Attempts  int
	CreatedAt string
	ExpiresAt string
	IPAddress string
	UserAgent string
}

// PAT represents a personal access token.
type PAT struct {
	ID          string
	UserID      string
	Name        string
	TokenHash   string
	TokenPrefix string
	LastUsedAt  string // empty if never used
	ExpiresAt   string // empty if no expiry
	CreatedAt   string
	RevokedAt   string // empty if not revoked

	// Restrictions (SC-51 – SC-56), interpreted by package access.
	Scopes             string   // space-separated "scope:level" grants
	RoleCap            string   // empty if the token's role is not capped
	ProductsRestricted bool     // true if the token reaches only ProductIDs
	ProductIDs         []string // products the token is restricted to
}

// ProductRole represents a user's role within a product.
type ProductRole struct {
	ID        string
	UserID    string
	ProductID string
	Role      string // "owner", "developer", "tester", "viewer"
	CreatedAt string
}

// Product role constants.
const (
	RoleOwner     = "owner"
	RoleDeveloper = "developer"
	RoleTester    = "tester"
	RoleViewer    = "viewer"
)

// RoleRank returns a numeric rank for comparing product roles: a higher rank
// means more permissions. Unknown roles rank -1.
func RoleRank(role string) int {
	switch role {
	case RoleViewer:
		return 0
	case RoleTester:
		return 1
	case RoleDeveloper:
		return 2
	case RoleOwner:
		return 3
	default:
		return -1
	}
}

// Invitation represents an invitation to register.
// PasswordResetToken is a pending password reset (SC-37). The raw token only
// exists in the email; TokenHash is its SHA-256.
type PasswordResetToken struct {
	ID        string
	UserID    string
	TokenHash string
	CreatedAt string
	ExpiresAt string
	UsedAt    string // empty until used
}

type Invitation struct {
	ID         string
	Email      string
	TokenHash  string
	InvitedBy  string
	ProductID  string // empty if not product-scoped
	Role       string // empty if not product-scoped
	AcceptedAt string // empty if not yet accepted
	ExpiresAt  string
	CreatedAt  string
}
