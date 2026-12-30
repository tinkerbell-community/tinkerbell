// Package inventory is a shim that keeps the attribute types' old import path compiling.
//
// Fork: the types moved into package tinkerbell with upstream's Hardware rework, and this package
// aliases them for one release (decision D4). New code imports package tinkerbell. The shim is
// removed in the release after.
package inventory

import t "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"

type (
	HardwareAttributes = t.HardwareAttributes
	Attributes         = t.Attributes
	CPU                = t.CPU
	CPUSocket          = t.CPUSocket
	Memory             = t.Memory
	MemoryModule       = t.MemoryModule
	BlockDevice        = t.BlockDevice
	NetworkInterface   = t.AttributeNetworkInterface
	NetworkPort        = t.NetworkPort
	LLDPNeighbor       = t.LLDPNeighbor
	GPUDevice          = t.GPUDevice
	PCIDevice          = t.PCIDevice
	Chassis            = t.Chassis
	Baseboard          = t.Baseboard
	BIOS               = t.BIOS
	Product            = t.Product
	BMC                = t.AttributeBMC
	PSU                = t.PSU
	TPM                = t.AttributeTPM
	StorageController  = t.StorageController
	ComponentStatus    = t.ComponentStatus
)
