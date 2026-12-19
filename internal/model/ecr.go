package model

const KindECRRepository = "ecr-repository"

// ECRRepositorySpec is an ECR repository: a record; its images live in the
// regional registry. The lifecycle policy is applied by internal/retention.
type ECRRepositorySpec struct {
	ARN                string  `json:"arn"`
	ImageTagMutability string  `json:"imageTagMutability"`
	ScanOnPush         bool    `json:"scanOnPush"`
	EncryptionType     string  `json:"encryptionType"`
	KMSKey             string  `json:"kmsKey,omitempty"`
	LifecyclePolicy    string  `json:"lifecyclePolicy,omitempty"`
	CreatedAt          float64 `json:"createdAt"`
}
