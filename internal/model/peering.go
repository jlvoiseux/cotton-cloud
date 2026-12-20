package model

// KindVPCPeering is a VPC peering connection.
//
// Peering is one-way, as the platform uses it (tools reaches dev): once
// accepted, the requester VPC's cluster nodes are attached to the accepter
// VPC's network, so the requester's pods reach the accepter's databases
// and nodes by address. Nothing else of the requester is attached (its
// databases stay out of the accepter's reach), and each attached node
// drops connections opened from the accepter's network: the accepter
// cannot open a connection into the requester.
const KindVPCPeering = "vpc-peering-connection"

type VPCPeeringSpec struct {
	RequesterVPC string `json:"requesterVpc"`
	AccepterVPC  string `json:"accepterVpc"`
	// State is the API's status code: pending-acceptance or active (and
	// deleted, once removed). Both VPCs are this account's, in its region.
	State string `json:"state"`
	// Options, recorded: allowDnsResolutionFromRemoteVpc per side.
	RequesterDNS bool `json:"requesterDns,omitempty"`
	AccepterDNS  bool `json:"accepterDns,omitempty"`
}

type VPCPeeringStatus struct {
	// Attached are the requester containers attached to the accepter's
	// network by this peering.
	Attached []string `json:"attached,omitempty"`
}
