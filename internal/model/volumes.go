package model

import (
	"path/filepath"
	"strings"
)

// Volume classes, served by the aws-ebs-csi-driver add-on. Every node of a
// cluster mounts the same storage, so a volume does not depend on the
// node it was created on: deleting a node, or scaling its group to zero,
// keeps the data, and the pod finds it again wherever it is rescheduled.
const (
	// StorageClassGP3 (the default class): a Docker volume per cluster,
	// removed with the cluster.
	StorageClassGP3 = "gp3"
	// StorageClassGP3Retain: another Docker volume per cluster, kept when
	// the cluster is deleted and then listed as orphaned.
	StorageClassGP3Retain = "gp3-retain"
	// StorageClassST1: a folder on the Mac, which survives even a reset
	// of the Docker VM.
	StorageClassST1 = "st1"
)

// Paths of the classes' storage in every node.
const (
	NodePathGP3       = "/var/lib/cotton/ebs"
	NodePathGP3Retain = "/var/lib/cotton/ebs-retain"
	NodePathST1       = "/var/lib/cotton/st1"
)

// ClusterVolume is the Docker volume backing gp3 in a cluster.
func ClusterVolume(instance, cluster string) string {
	return K3dClusterName(instance, cluster) + "-ebs"
}

// ClusterRetainVolume is the Docker volume backing gp3-retain.
func ClusterRetainVolume(instance, cluster string) string {
	return K3dClusterName(instance, cluster) + "-ebs-retain"
}

// RetainVolumeCluster is the cluster of a gp3-retain volume, from its name.
func RetainVolumeCluster(instance, volume string) (string, bool) {
	rest, ok := strings.CutPrefix(volume, instance+"-")
	if !ok {
		return "", false
	}
	return strings.CutSuffix(rest, "-ebs-retain")
}

// ST1Dir is the Mac folder backing st1 in a cluster.
func ST1Dir(volumesDir, instance, cluster string) string {
	return filepath.Join(volumesDir, instance, cluster, "st1")
}

// NodeVolumes are the mounts every node of a cluster gets.
// Without a volumes folder there is no st1.
func NodeVolumes(instance, cluster, volumesDir string) []string {
	v := []string{
		ClusterVolume(instance, cluster) + ":" + NodePathGP3,
		ClusterRetainVolume(instance, cluster) + ":" + NodePathGP3Retain,
	}
	if volumesDir != "" {
		v = append(v, ST1Dir(volumesDir, instance, cluster)+":"+NodePathST1)
	}
	return v
}
