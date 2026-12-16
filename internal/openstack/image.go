package openstack

import (
	"context"
	"fmt"
	"strings"

	"github.com/gophercloud/gophercloud/v2/openstack/image/v2/images"
)

// ResolveImageID returns imageID if set, or resolves an active Glance v2 image by exact name.
func (c *GophercloudClient) ResolveImageID(ctx context.Context, imageID, imageName string) (string, error) {
	if imageID != "" {
		return imageID, nil
	}
	if imageName == "" {
		return "", fmt.Errorf("image ID or name is required")
	}

	imgClient, err := c.imageClient()
	if err != nil {
		return "", err
	}

	allPages, err := images.List(imgClient, images.ListOpts{
		Name:   imageName,
		Status: images.ImageStatusActive,
	}).AllPages(ctx)
	if err != nil {
		return "", fmt.Errorf("list images named %q: %w", imageName, err)
	}

	allImages, err := images.ExtractImages(allPages)
	if err != nil {
		return "", fmt.Errorf("extract images named %q: %w", imageName, err)
	}

	var matched []images.Image
	for _, img := range allImages {
		if img.Name == imageName && img.Status == images.ImageStatusActive {
			matched = append(matched, img)
		}
	}

	switch len(matched) {
	case 0:
		return "", fmt.Errorf("active image %q: %w", imageName, ErrNotFound)
	case 1:
		return matched[0].ID, nil
	default:
		ids := make([]string, 0, len(matched))
		for _, img := range matched {
			ids = append(ids, img.ID)
		}
		return "", fmt.Errorf("image %q matched IDs [%s] (specify --openstack-image-id): %w",
			imageName, strings.Join(ids, ", "), ErrMultipleFound)
	}
}
