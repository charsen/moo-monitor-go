package laravel

import (
	"testing"

	laravel "go.laravel.com"
)

func TestPackageImplementsLaravelPackage(t *testing.T) {
	var _ laravel.Package = NewPackage(nil)
}
