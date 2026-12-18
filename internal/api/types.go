// Package api defines the JSON wire types shared by client and server.
// []byte fields are base64-encoded by encoding/json.
package api

import (
	"github.com/hearth-project/hearth-cli/internal/crypto"
)

// MaxChunkBytes bounds one uploaded ciphertext chunk.
const MaxChunkBytes = 8 << 20

// Header names for chunk uploads.
const (
	HeaderPlainLength   = "X-Hearth-Plain-Length"
	HeaderGeneration    = "X-Hearth-Generation"
	HeaderSize          = "X-Hearth-Size"
	HeaderClientVersion = "X-Hearth-Version" // client build, shown in the admin panel
	HeaderTotalCount    = "X-Hearth-Total-Count"

	HeaderLibraryVersion = "X-Hearth-Library-Version"
	HeaderLibrarySHA256  = "X-Hearth-Library-Sha256"
	HeaderDescription    = "X-Hearth-Description"   // URL-encoded
	HeaderTokenExpires   = "X-Hearth-Token-Expires" // unix seconds; updated sliding expiry
)

// MaxLibraryBytes bounds one compressed library bundle.
const MaxLibraryBytes = 32 << 20

type PreloginRequest struct {
	Email string `json:"email"`
}

type PreloginResponse struct {
	KDF  crypto.KDFParams `json:"kdf"`
	Salt []byte           `json:"salt"`
}

type RegisterRequest struct {
	Email               string           `json:"email"`
	KDF                 crypto.KDFParams `json:"kdf"`
	Salt                []byte           `json:"salt"`
	AuthKey             []byte           `json:"auth_key"`
	EncVaultKey         []byte           `json:"enc_vault_key"`
	EncVaultKeyRecovery []byte           `json:"enc_vault_key_recovery"`
	RecoveryAuth        []byte           `json:"recovery_auth"` // HKDF(recovery key), proves possession later
	InviteCode          string           `json:"invite_code,omitempty"`
}

// NewCredentials replaces the password; the vault key itself is unchanged.
type NewCredentials struct {
	KDF         crypto.KDFParams `json:"kdf"`
	Salt        []byte           `json:"salt"`
	AuthKey     []byte           `json:"auth_key"`
	EncVaultKey []byte           `json:"enc_vault_key"`
}

type ChangePasswordRequest struct {
	OldAuthKey []byte         `json:"old_auth_key"`
	New        NewCredentials `json:"new"`
}

// RotateRecoveryRequest replaces the recovery key (the old one leaked or was
// lost). The password proves it is the account owner; the vault key and
// every device keep working.
type RotateRecoveryRequest struct {
	AuthKey             []byte `json:"auth_key"`
	EncVaultKeyRecovery []byte `json:"enc_vault_key_recovery"`
	RecoveryAuth        []byte `json:"recovery_auth"`
}

// RecoveryDelegationRequest authorizes an offline operator key with the current password.
// An absent envelope withdraws the delegation and any pending reset code.
type RecoveryDelegationRequest struct {
	AuthKey  []byte `json:"auth_key"`
	Envelope []byte `json:"envelope,omitempty"`
}

type ResetCodeRequest struct {
	Email string          `json:"email"`
	Proof []byte          `json:"proof"`
	Claim []byte          `json:"claim"`
	New   *NewCredentials `json:"new,omitempty"`
}

type ResetCodeResponse struct {
	Envelope []byte `json:"envelope"`
}

type RecoveryRequest struct {
	Email        string          `json:"email"`
	RecoveryAuth []byte          `json:"recovery_auth"`
	New          *NewCredentials `json:"new,omitempty"` // nil: only fetch the wrapped vault key
}

type RecoveryResponse struct {
	EncVaultKeyRecovery []byte `json:"enc_vault_key_recovery"`
}

type LoginRequest struct {
	Email      string `json:"email"`
	AuthKey    []byte `json:"auth_key"`
	DeviceName string `json:"device_name"`
}

type LoginResponse struct {
	Token              string `json:"token"`
	DeviceID           string `json:"device_id"`
	ExpiresAt          int64  `json:"expires_at"`
	EncVaultKey        []byte `json:"enc_vault_key"`
	NeedsIdentityVault bool   `json:"needs_identity_vault,omitempty"`
}

// One-time install commands (made by the Hearth app or `hearth machine install-command`). The token in the command
// is "<id>.<secret>" (secret: 32 random bytes, base64url without padding).
type InstallLoginRequest struct {
	Email      string `json:"email"`
	ID         string `json:"id"`
	Auth       []byte `json:"auth"` // crypto.InstallAuth(secret)
	DeviceName string `json:"device_name"`
}

// InstallReuseRequest redeems the same proof from an already authenticated
// device. A successful request consumes the command and returns no key or token.
type InstallReuseRequest struct {
	Email    string `json:"email"`
	ID       string `json:"id"`
	Auth     []byte `json:"auth"`
	DeviceID string `json:"device_id"`
}

// InstallReuseResponse acknowledges reuse of this authenticated device.
type InstallReuseResponse struct {
	DeviceID string `json:"device_id"`
}

type InstallLoginResponse struct {
	Token              string `json:"token"`
	DeviceID           string `json:"device_id"`
	ExpiresAt          int64  `json:"expires_at"`
	EncVaultKeyInstall []byte `json:"enc_vault_key_install"`
}

// TransferConfig is what an admin keeps in <data>/transfer.json for
// `hearth transfer`: the service address, the shared service token and the
// path rules, so users need no settings of their own. Served to logged-in
// users only (GET /v1/transfer/config); per-user credentials (the AFS UGI)
// stay in each user's end-to-end encrypted secrets, only the name of that
// secret is set here.
type TransferConfig struct {
	URL          string                        `json:"url"`
	APIPrefix    string                        `json:"api_prefix,omitempty"`
	Token        string                        `json:"token,omitempty"`
	AFSUGISecret string                        `json:"afs_ugi_secret,omitempty"`
	Timeout      string                        `json:"timeout,omitempty"`
	Paths        map[string][]TransferPathRule `json:"paths,omitempty"`
}

// TransferPathRule rewrites a path prefix; {user} in To is the account name.
type TransferPathRule struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Device authorization scopes.
const (
	ScopeFull   = "full"
	ScopeWorker = "worker"
)

// EnrollKeyPrefix identifies serialized enrollment keys ("hek_<16hex-id>.<base64url-32byte-secret>").
const EnrollKeyPrefix = "hek_"

type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Alias is the name the user gave the machine ("" = none); shown as
	// "alias (name)" and used as its SSH host name.
	Alias    string         `json:"alias,omitempty"`
	Status   string         `json:"status"`
	LastSeen int64          `json:"last_seen"`
	LastIP   string         `json:"last_ip,omitempty"`
	Machine  map[string]any `json:"machine,omitempty"`
	Health   map[string]any `json:"health,omitempty"`
	HealthAt int64          `json:"health_at,omitempty"`
	// Env is the server's environment check of the machine: status (ok,
	// warn, error, unknown) and problems (missing or outdated tools, failed
	// checks, restore steps left).
	Env map[string]any `json:"env,omitempty"`
	// Online: the device talked to the server in the last few minutes (its
	// daemon heartbeats every minute) and did not sign off since.
	Online bool `json:"online"`
	// Scope is "full" (default when empty) or "worker" (vault-less scoped worker).
	Scope string `json:"scope,omitempty"`
	// Ephemeral marks short-lived worker devices subject to short-cycle idle GC.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// IdleTTLSecs overrides the idle timeout (in seconds) before an ephemeral device is GC'd.
	IdleTTLSecs int `json:"idle_ttl_secs,omitempty"`
	// EnrollKeyID is the enrollment key used to register this device, if any.
	EnrollKeyID string `json:"enroll_key_id,omitempty"`
}

// WorkerSSHEndpoint is the SSH reachability metadata reported by a worker
// device inside DeviceHeartbeat.Machine["ssh"] (stored in devices.machine_json).
// Scoped workers never receive vault.key and cannot write /v1/secrets; full
// clients read this alongside encrypted /v1/secrets endpoints.
type WorkerSSHEndpoint struct {
	Address   string   `json:"address"`
	Addresses []string `json:"addresses,omitempty"`
	Port      int      `json:"port"`
	User      string   `json:"user"`
	HostKey   string   `json:"host_key"`
	Updated   int64    `json:"updated"`
}

// AccountSSHKey is an authorized SSH public key synced in plaintext for the
// account so scoped worker devices can fetch authorized public keys read-only
// via GET /v1/account/ssh-keys without touching /v1/secrets or vault.key.
type AccountSSHKey struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Key      string `json:"key"`
	Device   bool   `json:"device"`
	DeviceID string `json:"device_id,omitempty"`
	Added    int64  `json:"added"`
}

// AccountSSHKeysPayload is the request/response body for /v1/account/ssh-keys.
type AccountSSHKeysPayload struct {
	Keys []AccountSSHKey `json:"keys"`
}

// EnrollKey describes a reusable (or bounded-use) enrollment key.
// Raw key format: "hek_<16hex-id>.<base64url-32byte-secret>". The client
// derives auth = crypto.InstallAuth(secret) and the server stores only
// sha256(auth), preserving zero-knowledge E2EE when scope="full" wraps
// EncVaultKey with crypto.InstallKey(secret) and omitting EncVaultKey for
// scope="worker".
type EnrollKey struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Scope       string   `json:"scope"`
	Ephemeral   bool     `json:"ephemeral,omitempty"`
	IdleTTLSecs int      `json:"idle_ttl_secs,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	MaxUses     int      `json:"max_uses,omitempty"`
	UsedCount   int      `json:"used_count"`
	CreatedAt   int64    `json:"created_at"`
	ExpiresAt   int64    `json:"expires_at,omitempty"`
	RevokedAt   int64    `json:"revoked_at,omitempty"`
}

// CreateEnrollKeyRequest registers a new enrollment key on the server.
type CreateEnrollKeyRequest struct {
	ID          string          `json:"id,omitempty"`
	Name        string          `json:"name,omitempty"`
	AuthHash    []byte          `json:"auth_hash"`
	Scope       string          `json:"scope,omitempty"`
	Ephemeral   bool            `json:"ephemeral,omitempty"`
	IdleTTLSecs int             `json:"idle_ttl_secs,omitempty"`
	TTLSecs     int64           `json:"ttl_secs,omitempty"`
	MaxUses     int             `json:"max_uses,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	EncVaultKey []byte          `json:"enc_vault_key,omitempty"`
	SSHKeys     []AccountSSHKey `json:"ssh_keys,omitempty"`
}

// CreateEnrollKeyResponse returns the created enrollment key metadata and account email.
type CreateEnrollKeyResponse struct {
	EnrollKey
	Email string `json:"email"`
}

// RevokeEnrollKeyResponse reports revocation of an enrollment key and any
// devices enrolled under it that were revoked in the same operation.
type RevokeEnrollKeyResponse struct {
	ID             string `json:"id"`
	DevicesRevoked int    `json:"devices_revoked"`
}

// EnrollLoginRequest redeems an enrollment key to register a device without a password.
type EnrollLoginRequest struct {
	ID          string         `json:"id"`
	Auth        []byte         `json:"auth"` // crypto.InstallAuth(secret)
	DeviceName  string         `json:"device_name"`
	Alias       string         `json:"alias,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	IdleTTLSecs int            `json:"idle_ttl_secs,omitempty"`
	Machine     map[string]any `json:"machine,omitempty"`
	Health      map[string]any `json:"health,omitempty"`
}

// EnrollLoginResponse is returned when an enrollment key is redeemed.
type EnrollLoginResponse struct {
	Token              string          `json:"token"`
	DeviceID           string          `json:"device_id"`
	Email              string          `json:"email"`
	Scope              string          `json:"scope"`
	Ephemeral          bool            `json:"ephemeral,omitempty"`
	IdleTTLSecs        int             `json:"idle_ttl_secs,omitempty"`
	Alias              string          `json:"alias,omitempty"`
	Tags               []string        `json:"tags,omitempty"`
	ExpiresAt          int64           `json:"expires_at"`
	EncVaultKeyInstall []byte          `json:"enc_vault_key_install,omitempty"`
	SSHKeys            []AccountSSHKey `json:"ssh_keys,omitempty"`
}

// MachineWaitResponse is the machine-readable payload emitted by `hearth machine wait`
// once a matching device is online and SSH-ready.
type MachineWaitResponse struct {
	Device    Device   `json:"device"`
	Alias     string   `json:"alias,omitempty"`
	Address   string   `json:"address,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	Port      int      `json:"port,omitempty"`
	User      string   `json:"user,omitempty"`
	HostKey   string   `json:"host_key,omitempty"`
	Relayed   bool     `json:"relayed,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// DeviceHeartbeat carries a machine/agent self-check. It is deliberately
// small and non-secret; the server only indexes it for discovery and status.
type DeviceHeartbeat struct {
	Machine map[string]any `json:"machine,omitempty"`
	Health  map[string]any `json:"health,omitempty"`
}

// HeartbeatResponse tells a reporting device what changed on the server:
// queued console intents, and a hash of the latest team packages it can
// read. The daemon syncs its library when the hash changes, so a new team
// version reaches connected machines without waiting for the next library
// poll.
type HeartbeatResponse struct {
	Intents      int    `json:"intents"`
	TeamRevision string `json:"team_revision,omitempty"`
}

// Error is the body of every non-2xx response. Generation/Size are set on
// 409 conflicts so the client can resynchronise.
type Error struct {
	Error      string `json:"error"`
	Generation int64  `json:"generation,omitempty"`
	Size       int64  `json:"size,omitempty"`
	LeaseOwner string `json:"lease_owner,omitempty"`
}

// DeviceRemoved is the error text of the 410 a machine gets once its owner
// removed it; the client then stops and deletes Hearth's own data there.
const DeviceRemoved = "device removed"

type CreateTeamRequest struct {
	Name string `json:"name"`
}

type Team struct {
	Name string `json:"name"`
	// Role: owner | maintainer (can publish) | member, or reader: not a
	// member, but one of the user's teams was given read access.
	Role string `json:"role"`
	// Via: for readers, the user's team the packages are shared with.
	Via string `json:"via,omitempty"`
}

// CreateInviteRequest makes a code that lets anyone with an account join.
type CreateInviteRequest struct {
	Role     string `json:"role"`      // member | maintainer (default) | owner (owners only)
	TTLHours int    `json:"ttl_hours"` // default 168 (a week), max 8760
	MaxUses  int    `json:"max_uses"`  // 0 = unlimited until it expires
}

type Invite struct {
	Code      string `json:"code"`
	Team      string `json:"team"`
	Role      string `json:"role"`
	ExpiresAt int64  `json:"expires_at"`
	MaxUses   int    `json:"max_uses,omitempty"`
}

type JoinTeamRequest struct {
	Code string `json:"code"`
}

// TeamShares: which teams can read this team's packages, and which teams
// share theirs with this one.
type TeamShares struct {
	SharedWith []string `json:"shared_with"`
	SharedFrom []string `json:"shared_from"`
}

type SetMemberRequest struct {
	Role string `json:"role"`
}

type Member struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

// Package is the latest version of a shared skill or agent.
type Package struct {
	Type        string `json:"type"` // skill | agent
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     int64  `json:"version"`
	SHA256      string `json:"sha256"`
	PublishedBy string `json:"published_by"`
	PublishedAt int64  `json:"published_at"`
	// Heat: uses by the team's members in the last 30 days, and by how
	// many of them (servers before 0.1.0-20261027 leave these 0). The list
	// is sorted hottest first.
	Uses  int64 `json:"uses,omitempty"`
	Users int64 `json:"users,omitempty"`
}

type PublishResponse struct {
	Version int64 `json:"version"`
	Created bool  `json:"created"` // false if identical to the latest version
}

// Secret is an end-to-end encrypted credential.
type Secret struct {
	ID         string `json:"id"`
	Ciphertext []byte `json:"ciphertext"`
	UpdatedAt  int64  `json:"updated_at"`
}

type SecretIndexEntry struct {
	ID       string `json:"id"`
	Metadata []byte `json:"metadata,omitempty"`
}

type PutSecretRequest struct {
	Metadata   []byte `json:"metadata,omitempty"`
	Ciphertext []byte `json:"ciphertext"`
}

// Limits for secrets.
const (
	MaxSecretBytes    = 64 << 10
	MaxSecretsPerUser = 500
)

// UsageCount is one user's count for a team package on one day (YYYY-MM-DD).
type UsageCount struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Day   string `json:"day"`
	Count int64  `json:"count"`
}

// UsagePruneRequest removes the caller's usage counts of these skills
// (deleted, renamed or test skills), every day.
type UsagePruneRequest struct {
	Names []string `json:"names"`
}

// UsageRank is a package's total over a period.
type UsageRank struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
	Users int64  `json:"users"`
}

// SearchHit is one result of a team package search.
type SearchHit struct {
	Type        string  `json:"type"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Version     int64   `json:"version"`
	Score       float64 `json:"score"`
}

// AccountUsage is GET /v1/account/usage.
type AccountUsage struct {
	Used         int64 `json:"used"`
	Quota        int64 `json:"quota"` // 0 = unlimited
	LibraryBytes int64 `json:"library_bytes"`
	SecretBytes  int64 `json:"secret_bytes"`
	Devices      int64 `json:"devices"`
}

// TeamRepo is a git repository bound to a team. The device (one of the
// owner's machines) syncs the repository's skills/ and agents/ into the
// team every day, or when someone asks (Requested), and proposes the
// team's new or changed items back to the repository as a review.
type TeamRepo struct {
	Team   string `json:"team,omitempty"`
	URL    string `json:"url"`
	Ref    string `json:"ref,omitempty"`     // branch ("" = the default branch)
	Push   string `json:"push,omitempty"`    // cr (refs/for/<ref>, a review), branch (a new branch), off
	NewDir string `json:"new_dir,omitempty"` // where new skills go in the repository ("skills")
	// CommitPrefix starts the review's commit message: an issue id the
	// repository's hooks require (icode: an iCafe card, e.g. "proj-123").
	CommitPrefix string `json:"commit_prefix,omitempty"`
	// Exclude names skills and agents left alone on both sides: neither
	// published into the team nor proposed to the repository.
	Exclude []string `json:"exclude,omitempty"`
	Device  string   `json:"device"`          // device id of the machine that syncs
	Owner   string   `json:"owner,omitempty"` // email of the owner who bound it
	// Set by the server.
	DeviceName string `json:"device_name,omitempty"`
	Requested  int64  `json:"requested_at,omitempty"`
	SyncedAt   int64  `json:"synced_at,omitempty"`
	Due        bool   `json:"due,omitempty"` // for the device: sync now
	// Reported by the device after a sync.
	Status string `json:"status,omitempty"` // ok, failed
	Detail string `json:"detail,omitempty"`
	Commit string `json:"commit,omitempty"`
	Review string `json:"review,omitempty"` // the review (CR / branch) pushed last
}
