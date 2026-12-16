package main

import "encoding/base64"

const piUltraLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
  <rect width="64" height="64" rx="16" fill="#1F1D1A"/>
  <path d="M15 22.5C17.8 19.8 21.4 19 26.5 19H49" stroke="#F6F4F1" stroke-width="5.2" stroke-linecap="round"/>
  <path d="M26 20V43.5C26 45.4 24.9 47 23.2 47.8" stroke="#F6F4F1" stroke-width="5.2" stroke-linecap="round"/>
  <path d="M39.5 20V40.5C39.5 44.3 41.3 46.5 44.6 46.5C46.8 46.5 48.4 45.5 49.5 43.8" stroke="#F6F4F1" stroke-width="5.2" stroke-linecap="round"/>
  <path d="M49 10L51.1 14.9L56 17L51.1 19.1L49 24L46.9 19.1L42 17L46.9 14.9L49 10Z" fill="#10B981"/>
</svg>`

func pluginLogoDataURI() string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(piUltraLogoSVG))
}
