package model

import "errors"

func (n Node) ValidateAccess() error {
	if n.UploadMbps < 0 || n.DownloadMbps < 0 {
		return errors.New("invalid host bandwidth")
	}
	switch n.NodeRole {
	case "", "direct", "residential", "relay":
	default:
		return errors.New("invalid node_role")
	}
	switch n.AccessMode {
	case "", "direct", "byo_relay", "managed_relay_only":
	default:
		return errors.New("invalid access_mode")
	}
	return n.Routing.ValidateAllowedSources()
}

func (r *NodeRouting) ValidateAllowedSources() error {
	if r == nil {
		return nil
	}
	if len(r.AllowedSourceCIDRs) > 64 {
		return errors.New("allowed_source_cidrs must contain at most 64 entries")
	}
	for _, source := range r.AllowedSourceCIDRs {
		if _, err := ParseSourcePrefix(source); err != nil {
			return err
		}
	}
	return nil
}
