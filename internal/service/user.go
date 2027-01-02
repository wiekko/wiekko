// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"wiekko.net/internal/access"
	"wiekko.net/internal/auth"
	"wiekko.net/internal/model"
	"wiekko.net/internal/store"
)

// UserService handles user account operations.
type UserService struct {
	// tx groups multi-step writes into one transaction (nil in unit tests).
	tx           store.Transactor
	users        store.UserStore
	sessions     store.SessionStore
	settings     store.SettingStore
	invitations  store.InvitationStore
	products     store.ProductStore
	productRoles store.ProductRoleStore
	audit        store.AuditStore
	external     store.ExternalStore
	provider     auth.Provider

	// regLimiter bounds account creation per client address; nil disables it.
	regLimiter *attemptLimiter
}

// Errors returned when a new account would clash with an existing one. Their
// messages are shown to the person registering.
var (
	ErrUsernameTaken = errors.New("this username is already taken")
	ErrEmailTaken    = errors.New("an account with this email address already exists")
)

// AccountInputError is a problem with what someone entered to create an
// account: a missing field, a password the policy rejects. Its message is
// meant for that person.
type AccountInputError struct{ Err error }

func (e *AccountInputError) Error() string { return e.Err.Error() }
func (e *AccountInputError) Unwrap() error { return e.Err }

func inputError(err error) error { return &AccountInputError{Err: err} }

// Errors returned for invitation tokens that cannot be used. Their messages
// are shown to the person holding the link.
var (
	ErrInvitationInvalid  = errors.New("invalid invitation token")
	ErrInvitationAccepted = errors.New("invitation already accepted")
	ErrInvitationExpired  = errors.New("invitation expired")
)

// InvitationDetails describes a usable invitation to the person holding its link.
type InvitationDetails struct {
	Email       string
	ProductName string // empty for an invitation to the installation only
	Role        string // empty for an invitation to the installation only
}

// RegisterInput contains the fields required to register a new user.
type RegisterInput struct {
	Username    string
	Email       string
	DisplayName string
	Password    string
	// External connects the account to a person at the external sign-in
	// provider, in place of a password (FR-184).
	External *ExternalIdentityInput
	// ClientIP is the address the request came from, for the limit on
	// account creation per address. Empty: not limited (internal callers).
	ClientIP string
}

// UpdateProfileInput contains the fields that can be updated on a user profile.
type UpdateProfileInput struct {
	Email       *string
	DisplayName *string
}

// Register creates a new user account (self-registration).
func (s *UserService) Register(ctx context.Context, input RegisterInput) (*model.User, error) {
	enabled, err := s.settings.Get(ctx, "self_registration_enabled")
	if err != nil || enabled != "true" {
		return nil, inputError(errors.New("self-registration is disabled"))
	}
	if err := s.countRegistration(input.ClientIP); err != nil {
		return nil, err
	}

	input, err = normalizeRegisterInput(input)
	if err != nil {
		return nil, err
	}
	if err := s.ensureAvailable(ctx, input.Username, input.Email); err != nil {
		return nil, err
	}

	hash, err := s.initialPasswordHash(ctx, input)
	if err != nil {
		return nil, err
	}

	moderation, _ := s.settings.Get(ctx, "moderation_enabled")
	status := model.UserStatusActive
	if moderation == "true" {
		status = model.UserStatusPendingApproval
	}

	now := time.Now().UTC().Format(time.RFC3339)
	user := &model.User{
		ID:           uuid.New().String(),
		Username:     input.Username,
		Email:        input.Email,
		DisplayName:  input.DisplayName,
		PasswordHash: hash,
		IsAdmin:      false,
		Status:       status,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	err = inTx(ctx, s.tx, func(ctx context.Context) error { return s.createAccount(ctx, user, input.External) })
	if err != nil {
		return nil, err
	}
	return user, nil
}

// initialPasswordHash hashes the password of a new account. An account created
// through the external provider has none.
func (s *UserService) initialPasswordHash(ctx context.Context, input RegisterInput) (string, error) {
	if input.External != nil {
		return "", nil
	}
	return s.validateAndHashPassword(ctx, input.Password)
}

// createAccount stores the account of someone who signed up, with the
// connection to the external provider if it came from there; that leaves two
// entries in the audit trail. Call it in a transaction.
func (s *UserService) createAccount(ctx context.Context, user *model.User, external *ExternalIdentityInput) error {
	if err := s.users.Create(ctx, user); err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	if external == nil {
		return nil
	}
	if err := s.auditUser(ctx, user.ID, "create"); err != nil {
		return err
	}
	return s.createConnection(ctx, user.ID, external)
}

// AdminCreateUser creates an account on behalf of someone else (FR-182), and
// records it in the audit trail. Administrators only. The account is active at
// once, without moderation, and has neither the administrator role nor any
// product role. Its owner has to replace the initial password at the first
// sign-in. No email is sent: the administrator passes the credentials on.
func (s *UserService) AdminCreateUser(ctx context.Context, actor *model.User, input RegisterInput) (*model.User, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	input, err := normalizeRegisterInput(input)
	if err != nil {
		return nil, err
	}
	if err := s.ensureAvailable(ctx, input.Username, input.Email); err != nil {
		return nil, err
	}
	hash, err := s.validateAndHashPassword(ctx, input.Password)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	user := &model.User{
		ID:                 uuid.New().String(),
		Username:           input.Username,
		Email:              input.Email,
		DisplayName:        input.DisplayName,
		PasswordHash:       hash,
		Status:             model.UserStatusActive,
		MustChangePassword: true,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	err = inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := s.users.Create(ctx, user); err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		return s.audit.Create(ctx, &model.AuditEntry{
			ID: uuid.New().String(), EntityType: AuditEntityUser, EntityID: user.ID,
			UserID: actor.ID, Action: "create", CreatedAt: now,
		})
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

// LookupInvitation returns what a usable invitation offers, for the page its
// link opens. Accepted, expired and unknown tokens are reported as errors.
func (s *UserService) LookupInvitation(ctx context.Context, rawToken string) (*InvitationDetails, error) {
	if rawToken == "" {
		return nil, ErrInvitationInvalid
	}
	return s.lookupInvitation(ctx, hashPATToken(rawToken))
}

func (s *UserService) lookupInvitation(ctx context.Context, tokenHash string) (*InvitationDetails, error) {
	inv, err := s.usableInvitationByHash(ctx, tokenHash)
	if err != nil {
		return nil, err
	}
	details := &InvitationDetails{Email: inv.Email, Role: inv.Role}
	if inv.ProductID != "" && s.products != nil {
		if p, err := s.products.GetByID(ctx, inv.ProductID); err == nil {
			details.ProductName = p.Name
		}
	}
	return details, nil
}

// AcceptInvitation registers a user from an invitation token. A product
// invitation also makes the new user a member of that product with the
// invited role (FR-77).
func (s *UserService) AcceptInvitation(ctx context.Context, rawToken string, input RegisterInput) (*model.User, error) {
	return s.acceptInvitation(ctx, hashPATToken(rawToken), input)
}

func (s *UserService) acceptInvitation(ctx context.Context, tokenHash string, input RegisterInput) (*model.User, error) {
	if err := s.countRegistration(input.ClientIP); err != nil {
		return nil, err
	}
	inv, err := s.usableInvitationByHash(ctx, tokenHash)
	if err != nil {
		return nil, err
	}

	// The invitation was sent to one address; the account gets that address.
	if inv.Email != "" {
		if strings.TrimSpace(input.Email) == "" {
			input.Email = inv.Email
		} else if !strings.EqualFold(strings.TrimSpace(input.Email), inv.Email) {
			return nil, inputError(fmt.Errorf("this invitation is for %s; register with that email address", inv.Email))
		}
	}
	input, err = normalizeRegisterInput(input)
	if err != nil {
		return nil, err
	}
	if err := s.ensureAvailable(ctx, input.Username, input.Email); err != nil {
		return nil, err
	}

	hash, err := s.initialPasswordHash(ctx, input)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	user := &model.User{
		ID:           uuid.New().String(),
		Username:     input.Username,
		Email:        input.Email,
		DisplayName:  input.DisplayName,
		PasswordHash: hash,
		IsAdmin:      false,
		Status:       model.UserStatusActive, // invitation accounts skip moderation (FR-69)
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	// The account, its membership and the used-up invitation stand or fall
	// together. MarkAccepted only succeeds for an invitation nobody accepted
	// meanwhile, so of two concurrent accepts the second rolls back.
	err = inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := s.createAccount(ctx, user, input.External); err != nil {
			return err
		}
		if inv.ProductID != "" {
			if err := s.productRoles.Create(ctx, &model.ProductRole{
				ID:        uuid.New().String(),
				UserID:    user.ID,
				ProductID: inv.ProductID,
				Role:      inv.Role,
				CreatedAt: now,
			}); err != nil {
				return fmt.Errorf("add product membership: %w", err)
			}
		}
		if err := s.invitations.MarkAccepted(ctx, inv.ID, now); err != nil {
			if errors.Is(err, store.ErrNotChanged) {
				return ErrInvitationAccepted
			}
			return fmt.Errorf("mark invitation accepted: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

// countRegistration counts one attempt to create an account from clientIP and
// returns an *AttemptsBlockedError once the address has used up its attempts
// (registrationMaxPerAddress within RegistrationWindow). Every attempt counts,
// whether it succeeds or not: each may cost a password hash.
func (s *UserService) countRegistration(clientIP string) error {
	if clientIP == "" {
		return nil
	}
	key := limiterIP(clientIP)
	if err := s.regLimiter.check(key); err != nil {
		return err
	}
	s.regLimiter.add(key)
	return nil
}

// usableInvitation resolves a raw invitation token to an invitation that has
// neither been accepted nor expired.
func (s *UserService) usableInvitation(ctx context.Context, rawToken string) (*model.Invitation, error) {
	if rawToken == "" {
		return nil, ErrInvitationInvalid
	}
	return s.usableInvitationByHash(ctx, hashPATToken(rawToken))
}

func (s *UserService) usableInvitationByHash(ctx context.Context, tokenHash string) (*model.Invitation, error) {
	inv, err := s.invitations.GetByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, ErrInvitationInvalid
	}
	if inv.AcceptedAt != "" {
		return nil, ErrInvitationAccepted
	}
	expiresAt, err := time.Parse(time.RFC3339, inv.ExpiresAt)
	if err != nil || time.Now().UTC().After(expiresAt) {
		return nil, ErrInvitationExpired
	}
	return inv, nil
}

// normalizeRegisterInput trims the identifying fields, checks the required
// ones and falls back to the username as display name.
func normalizeRegisterInput(input RegisterInput) (RegisterInput, error) {
	input.Username = strings.TrimSpace(input.Username)
	input.Email = strings.TrimSpace(input.Email)
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	if input.External != nil {
		if input.Username == "" || input.Email == "" {
			return input, inputError(errors.New("username and email are required"))
		}
	} else if input.Username == "" || input.Email == "" || input.Password == "" {
		return input, inputError(errors.New("username, email and password are required"))
	}
	if input.DisplayName == "" {
		input.DisplayName = input.Username
	}
	if err := validateEmail(input.Email); err != nil {
		return input, err
	}
	if err := validateDisplayName(input.DisplayName); err != nil {
		return input, err
	}
	return input, nil
}

const (
	maxEmailLength       = 254 // RFC 5321
	maxDisplayNameLength = 100
)

// validateEmail checks that email is a plain address ("ada@example.com"),
// already trimmed. The address is not verified â€” wiekko sends no email â€” but
// it is shown to administrators and owners and must not be free text.
func validateEmail(email string) error {
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > maxEmailLength {
		return inputError(errors.New("enter a valid email address, like name@example.com"))
	}
	return nil
}

func validateDisplayName(name string) error {
	if name == "" {
		return inputError(errors.New("the display name must not be empty"))
	}
	if utf8.RuneCountInString(name) > maxDisplayNameLength {
		return inputError(fmt.Errorf("the display name must not be longer than %d characters", maxDisplayNameLength))
	}
	return nil
}

// ensureAvailable reports a clash with an existing account before the insert,
// so the person registering gets a clear message instead of a database error.
func (s *UserService) ensureAvailable(ctx context.Context, username, email string) error {
	if _, err := s.users.GetByUsername(ctx, username); err == nil {
		return ErrUsernameTaken
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check username: %w", err)
	}
	if _, err := s.users.GetByEmail(ctx, email); err == nil {
		return ErrEmailTaken
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check email: %w", err)
	}
	return nil
}

// GetByID returns a user by ID.
func (s *UserService) GetByID(ctx context.Context, id string) (*model.User, error) {
	return s.users.GetByID(ctx, id)
}

// List returns users matching the filter.
func (s *UserService) List(ctx context.Context, filter store.UserFilter) ([]*model.User, error) {
	return s.users.List(ctx, filter)
}

// UpdateProfile updates the user's profile fields.
func (s *UserService) UpdateProfile(ctx context.Context, id string, input UpdateProfileInput) (*model.User, error) {
	user, err := s.users.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if input.Email != nil {
		email := strings.TrimSpace(*input.Email)
		if err := validateEmail(email); err != nil {
			return nil, err
		}
		if !strings.EqualFold(email, user.Email) {
			// Checked here so the person gets a clear message, not the
			// database's complaint about its unique index.
			if other, err := s.users.GetByEmail(ctx, email); err == nil && other.ID != user.ID {
				return nil, ErrEmailTaken
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("check email: %w", err)
			}
		}
		user.Email = email
	}
	if input.DisplayName != nil {
		name := strings.TrimSpace(*input.DisplayName)
		if err := validateDisplayName(name); err != nil {
			return nil, err
		}
		user.DisplayName = name
	}
	user.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := s.users.Update(ctx, user); err != nil {
		return nil, err
	}
	return user, nil
}

// ChangePassword changes a user's own password and signs the user out
// everywhere else: whoever may have known the old password could also hold a
// session. keepSessionID is the session the change was made from, which stays
// valid; pass "" when there is none (a request with an access token).
// Users without a password set their first one after confirming at their
// external provider; oldPassword is then empty.
func (s *UserService) ChangePassword(ctx context.Context, id, oldPassword, newPassword, keepSessionID string) error {
	user, err := s.users.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if !user.HasPassword() {
		// Their first password: they confirm who they are at the external
		// provider instead (FR-184).
		if err := confirmedByProvider(ctx, s.sessions, user); err != nil {
			return err
		}
	} else if err := s.provider.VerifyPassword(oldPassword, user.PasswordHash); err != nil {
		return errors.New("current password is incorrect")
	}
	if err := s.ensurePasswordReplaced(user, newPassword); err != nil {
		return err
	}
	hash, err := s.validateAndHashPassword(ctx, newPassword)
	if err != nil {
		return err
	}
	if err := s.users.UpdatePassword(ctx, id, hash, false); err != nil {
		return err
	}
	return s.endSessions(ctx, id, keepSessionID)
}

// ErrPasswordNotReplaced is returned when a user who has to replace a password
// chosen by an administrator enters that same password again.
var ErrPasswordNotReplaced = errors.New("choose a password other than the one an administrator set for you")

// ensurePasswordReplaced refuses to end a pending password change (FR-182)
// with the password that was to be replaced.
func (s *UserService) ensurePasswordReplaced(user *model.User, newPassword string) error {
	if user.MustChangePassword && s.provider.VerifyPassword(newPassword, user.PasswordHash) == nil {
		return inputError(ErrPasswordNotReplaced)
	}
	return nil
}

// endSessions deletes the user's web sessions except keepSessionID (none if
// empty), after a password change. Access tokens are not affected.
func (s *UserService) endSessions(ctx context.Context, userID, keepSessionID string) error {
	var err error
	if keepSessionID == "" {
		err = s.sessions.DeleteByUserID(ctx, userID)
	} else {
		err = s.sessions.DeleteByUserIDExcept(ctx, userID, keepSessionID)
	}
	if err != nil {
		return fmt.Errorf("the password was changed, but signing out other sessions failed: %w", err)
	}
	return nil
}

// ErrLastAdmin is returned when an action would leave the instance without an
// active administrator. Nobody could then manage users or settings, and there
// is no way back in short of editing the database.
var ErrLastAdmin = errors.New("this is the only active administrator and cannot be locked, deleted or lose that role")

// ensureNotLastAdmin refuses to take the last active administrator out of
// service (by locking or deleting the account, or withdrawing the role).
func (s *UserService) ensureNotLastAdmin(ctx context.Context, targetID string) error {
	// Inside the caller's transaction, the lock keeps two administrators from
	// removing each other at the same time and leaving none.
	if err := lock(ctx, s.tx, lockAdmins); err != nil {
		return err
	}
	target, err := s.users.GetByID(ctx, targetID)
	if err != nil {
		return err
	}
	last, err := s.IsLastAdmin(ctx, target)
	if err != nil {
		return err
	}
	if last {
		return ErrLastAdmin
	}
	return nil
}

// IsLastAdmin reports whether target is the only administrator with an active
// account.
func (s *UserService) IsLastAdmin(ctx context.Context, target *model.User) (bool, error) {
	if !target.IsAdmin || target.Status != model.UserStatusActive {
		return false, nil
	}
	active, err := s.users.List(ctx, store.UserFilter{Status: model.UserStatusActive})
	if err != nil {
		return false, fmt.Errorf("list administrators: %w", err)
	}
	for _, u := range active {
		if u.IsAdmin && u.ID != target.ID {
			return false, nil
		}
	}
	return true, nil
}

// ErrAdminInactive is returned when an account that cannot sign in is to
// become an administrator.
var ErrAdminInactive = errors.New("only users with an active account can become administrators")

// Audit actions for the administrator role (FR-181). The entries belong to no
// product; their entity is the user whose role changed.
const (
	AuditEntityUser          = "user"
	AuditActionGrantAdmin    = "grant_admin"
	AuditActionWithdrawAdmin = "withdraw_admin"
)

// AdminSetAdmin makes a user an administrator or withdraws that role again
// (FR-181), and records it in the audit trail. Administrators only. It reports
// whether anything changed. Rights are read anew on every request, so a
// withdrawal also ends the administrator rights of open sessions and tokens.
func (s *UserService) AdminSetAdmin(ctx context.Context, actor *model.User, targetID string, isAdmin bool) (changed bool, err error) {
	if err := requireAdmin(actor); err != nil {
		return false, err
	}
	err = inTx(ctx, s.tx, func(ctx context.Context) error {
		// Also taken by locking and deleting accounts, so that neither the
		// status nor the number of administrators changes underneath.
		if err := lock(ctx, s.tx, lockAdmins); err != nil {
			return err
		}
		target, err := s.users.GetByID(ctx, targetID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: user", ErrNotFound)
		} else if err != nil {
			return err
		}
		if target.IsAdmin == isAdmin {
			return nil
		}
		action := AuditActionGrantAdmin
		if isAdmin {
			if target.Status != model.UserStatusActive {
				return ErrAdminInactive
			}
		} else {
			action = AuditActionWithdrawAdmin
			last, err := s.IsLastAdmin(ctx, target)
			if err != nil {
				return err
			}
			if last {
				return ErrLastAdmin
			}
		}
		if err := s.users.UpdateAdmin(ctx, targetID, isAdmin); err != nil {
			return fmt.Errorf("change administrator role: %w", err)
		}
		changed = true
		return s.audit.Create(ctx, &model.AuditEntry{
			ID: uuid.New().String(), EntityType: AuditEntityUser, EntityID: targetID,
			UserID: actor.ID, Action: action, CreatedAt: time.Now().UTC().Format(time.RFC3339),
		})
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

// SoleOwnerError is returned when users ask to delete their own account while
// products depend on them as the only owner with an active account (DF-14).
type SoleOwnerError struct{ Products []*model.Product }

// Error names the first product only: the page shows the message in a toast,
// and lists all products on the profile page.
func (e *SoleOwnerError) Error() string {
	what := "a product"
	if len(e.Products) > 0 {
		name := []rune(e.Products[0].Name)
		if len(name) > 40 {
			name = append(name[:40], '…')
		}
		what = "“" + string(name) + "”"
	}
	if n := len(e.Products) - 1; n == 1 {
		what += " and 1 more product"
	} else if n > 1 {
		what += fmt.Sprintf(" and %d more products", n)
	}
	return "you are the only active owner of " + what + "; make another member an owner or delete the product first"
}

// SoleOwnerProducts returns the products that have no owner with an active
// account besides the given user, ordered by name: what is left without an
// owner if that account is locked or deleted (DF-14).
func (s *UserService) SoleOwnerProducts(ctx context.Context, userID string) ([]*model.Product, error) {
	return s.products.ListWithoutOtherActiveOwner(ctx, userID)
}

// ensureNotSoleOwner refuses when products depend on the user as their only
// active owner.
func (s *UserService) ensureNotSoleOwner(ctx context.Context, userID string) error {
	roles, err := s.productRoles.ListByUserID(ctx, userID)
	if err != nil {
		return fmt.Errorf("list product roles: %w", err)
	}
	// The lock that team changes take keeps a co-owner from stepping down, or
	// deleting their account, at the same time. Sorted, so that two co-owners
	// of several products do not wait for each other.
	var owned []string
	for _, r := range roles {
		if r.Role == model.RoleOwner {
			owned = append(owned, r.ProductID)
		}
	}
	slices.Sort(owned)
	for _, id := range owned {
		if err := lock(ctx, s.tx, lockMembers(id)); err != nil {
			return err
		}
	}
	products, err := s.SoleOwnerProducts(ctx, userID)
	if err != nil {
		return fmt.Errorf("list solely owned products: %w", err)
	}
	if len(products) > 0 {
		return &SoleOwnerError{Products: products}
	}
	return nil
}

// RequestDeletion marks a user's account for deletion. From a web session it
// needs the user's current password as confirmation: deleting an account
// cannot be undone, and a session alone (an unlocked laptop) must not be
// enough. A request made with a token passes password as "". It is refused
// while the user is the only active owner of a product (SoleOwnerError).
func (s *UserService) RequestDeletion(ctx context.Context, id, password string) error {
	if access.FromContext(ctx) == nil {
		user, err := s.users.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if err := confirmIdentity(ctx, s.provider, s.sessions, user, password); err != nil {
			return err
		}
	}
	moderation, _ := s.settings.Get(ctx, "moderation_enabled")
	return inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := s.ensureNotLastAdmin(ctx, id); err != nil {
			return err
		}
		if err := s.ensureNotSoleOwner(ctx, id); err != nil {
			return err
		}
		if moderation == "true" {
			return s.users.UpdateStatus(ctx, id, model.UserStatusDeletionRequested)
		}
		// No moderation: delete immediately (FR-72).
		return s.users.Delete(ctx, id)
	})
}

// AdminSetPassword sets a new password for any user (admin only) and ends all
// of that user's sessions. Someone else's password is a temporary one: that
// user has to replace it at the next sign-in (FR-182). keepSessionID is the administrator's own session:
// it only matches when administrators reset their own password, which then
// does not sign them out.
func (s *UserService) AdminSetPassword(ctx context.Context, actor *model.User, targetID, newPassword, keepSessionID string) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	isSelf := actor.ID == targetID
	if isSelf {
		if err := s.ensurePasswordReplaced(actor, newPassword); err != nil {
			return err
		}
	}
	hash, err := s.validateAndHashPassword(ctx, newPassword)
	if err != nil {
		return err
	}
	// The new password and the end of the old sessions go together.
	return inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := s.users.UpdatePassword(ctx, targetID, hash, !isSelf); err != nil {
			return err
		}
		return s.endSessions(ctx, targetID, keepSessionID)
	})
}

// AdminLockUser locks a user account. It works at once even if that leaves
// products without an active owner: locking is a security measure. Callers
// tell the administrator which products (SoleOwnerProducts).
func (s *UserService) AdminLockUser(ctx context.Context, targetID string) error {
	return inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := s.ensureNotLastAdmin(ctx, targetID); err != nil {
			return err
		}
		return s.users.UpdateStatus(ctx, targetID, model.UserStatusLocked)
	})
}

// AdminUnlockUser unlocks a user account.
func (s *UserService) AdminUnlockUser(ctx context.Context, targetID string) error {
	return s.users.UpdateStatus(ctx, targetID, model.UserStatusActive)
}

// AdminDeleteUser deletes a user account and all associated data. Like
// AdminLockUser, it leaves it to the caller to warn about products that lose
// their only active owner.
func (s *UserService) AdminDeleteUser(ctx context.Context, targetID string) error {
	return inTx(ctx, s.tx, func(ctx context.Context) error {
		if err := s.ensureNotLastAdmin(ctx, targetID); err != nil {
			return err
		}
		return s.users.Delete(ctx, targetID)
	})
}

// AdminApproveUser approves a pending user account.
func (s *UserService) AdminApproveUser(ctx context.Context, targetID string) error {
	user, err := s.users.GetByID(ctx, targetID)
	if err != nil {
		return err
	}
	if user.Status != model.UserStatusPendingApproval {
		return errors.New("user is not pending approval")
	}
	return s.users.UpdateStatus(ctx, targetID, model.UserStatusActive)
}

// validateAndHashPassword loads the password policy, validates the password against it,
// and returns the hashed password.
func (s *UserService) validateAndHashPassword(ctx context.Context, password string) (string, error) {
	policy, err := s.loadPasswordPolicy(ctx)
	if err != nil {
		return "", fmt.Errorf("load password policy: %w", err)
	}
	if err := s.provider.ValidatePassword(password, policy); err != nil {
		return "", inputError(err)
	}
	hash, err := s.provider.HashPassword(password)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return hash, nil
}

func (s *UserService) loadPasswordPolicy(ctx context.Context) (auth.PasswordPolicy, error) {
	policy := auth.PasswordPolicy{
		MinLength:        10,
		RequireUppercase: true,
		RequireLowercase: true,
		RequireDigit:     true,
		RequireSpecial:   false,
	}

	if v, err := s.settings.Get(ctx, "password_min_length"); err == nil {
		if n, err := strconv.Atoi(v); err == nil {
			policy.MinLength = n
		}
	}
	if v, err := s.settings.Get(ctx, "password_require_uppercase"); err == nil {
		policy.RequireUppercase = v == "true"
	}
	if v, err := s.settings.Get(ctx, "password_require_lowercase"); err == nil {
		policy.RequireLowercase = v == "true"
	}
	if v, err := s.settings.Get(ctx, "password_require_digit"); err == nil {
		policy.RequireDigit = v == "true"
	}
	if v, err := s.settings.Get(ctx, "password_require_special"); err == nil {
		policy.RequireSpecial = v == "true"
	}

	return policy, nil
}
