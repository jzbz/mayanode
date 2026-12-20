package mayachain

import "github.com/blang/semver"

// versionedMgr is a Manager that reports a fixed consensus version, for
// exercising behaviour on both sides of a version gate.
type versionedMgr struct {
	Manager
	version semver.Version
}

func (m versionedMgr) GetVersion() semver.Version { return m.version }

func dummyMgrAtVersion(mgr Manager, version string) versionedMgr {
	return versionedMgr{Manager: mgr, version: semver.MustParse(version)}
}
