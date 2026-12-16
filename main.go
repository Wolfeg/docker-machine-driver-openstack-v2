package main

import (
	"github.com/docker/machine/libmachine/drivers/plugin"

	"github.com/wolfeg/docker-machine-driver-openstack-v2/internal/driver"
)

func main() {
	plugin.RegisterDriver(driver.NewDriver("", ""))
}
