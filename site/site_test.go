package site

import "testing"

func TestIsHashed(t *testing.T) {
	for name, want := range map[string]bool{
		"main-KZKW5DD4.js": true, "chunk-4gyQyQoE.js": true, "assets/index-BkD3f_2a.css": true, "static/js/main.8f3a9c21.js": true, "a-3f9c1d2b7e6a5048.js": true, "Inter-B8x9dQ2k.woff2": true,
		"app.js": false, "app-settings.js": false, "app-Version2.js": false, "app-20240101.js": false, "polyfills-es2015.js": false, "jquery-3.7.1.min.js": false, "photo-IMG_2024.jpg": false, "index.html": false,
	} {
		if isHashed(name) != want {
			t.Errorf("%s has a hash: %v", name, !want)
		}
	}
}
