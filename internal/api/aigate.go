package api

type AIGateSessionRequest struct {
	Verifier     string `json:"verifier"`
	DeviceName   string `json:"device_name"`
	AuthKey      []byte `json:"auth_key,omitempty"`
	InstallID    string `json:"install_id,omitempty"`
	InstallAuth  []byte `json:"install_auth,omitempty"`
	Email        string `json:"email"`
	BootstrapKey []byte `json:"bootstrap_key,omitempty"`
}
