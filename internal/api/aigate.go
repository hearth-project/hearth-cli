package api

type AIGateSessionRequest struct {
	Verifier     string `json:"verifier"`
	DeviceName   string `json:"device_name"`
	AuthKey      []byte `json:"auth_key,omitempty"`
	InstallID    string `json:"install_id,omitempty"`
	InstallAuth  []byte `json:"install_auth,omitempty"`
	Email        string `json:"email"`
	BootstrapKey []byte `json:"bootstrap_key,omitempty"`
	ResetVault   bool   `json:"reset_vault,omitempty"`
}

type AIGateVaultRequest struct {
	VaultKey []byte `json:"vault_key"`
}

type AIGateStartRequest struct {
	Challenge           string `json:"challenge"`
	LoopbackRedirectURI string `json:"loopback_redirect_uri,omitempty"`
}

type AIGateStartResponse struct {
	NeedLoopback bool   `json:"need_loopback,omitempty"`
	State        string `json:"state,omitempty"`
	AuthorizeURL string `json:"authorize_url,omitempty"`
	QRURL        string `json:"qr_url,omitempty"`
	ExpiresIn    int    `json:"expires_in,omitempty"`
}

type AIGateCallbackRequest struct {
	State            string `json:"state"`
	Code             string `json:"code,omitempty"`
	Error            string `json:"error,omitempty"`
	ErrorDescription string `json:"error_description,omitempty"`
}

type AIGatePollRequest struct {
	State     string `json:"state"`
	Challenge string `json:"challenge"`
}

type AIGatePollResponse struct {
	Status string `json:"status"` // "pending" | "scanned" | "ready"
	Email  string `json:"email,omitempty"`
}
