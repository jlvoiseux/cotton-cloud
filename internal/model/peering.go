package model

// KindVPCPeering is a VPC peering connection.
//
// Peering is one-way, as the platform uses it (tools reaches dev): once
// accepted, the requester VPC's containers (cluster nodes, databases) are
// attached to the accepter VPC's network, so its pods and services reach
// the accepter's by address. The accepter's containers are not attached
// to the requester's network; Docker networks cannot route, so a
// connection the accepter opens towards a requester address only works
// to the attached containers' addresses on its own network.
const KindVPCPeering = "vpc-peering-connection"

type VPCPeeringSpec struct {
	RequesterVPC string `json:"requesterVpc"`
	AccepterVPC  string `json:"accepterVpc"`
	PeerOwnerID  string `json:"peerOwnerId"`
	PeerRegion   string `json:"peerRegion"`
	// State is the API's status code: pending-acceptance, active,
	// rejected (and deleted, once removed).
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
