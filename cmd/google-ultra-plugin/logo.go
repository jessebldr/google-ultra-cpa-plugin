package main

import "encoding/base64"

const googleUltraLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
  <defs>
    <linearGradient id="gu-bg" x1="8" y1="6" x2="56" y2="58" gradientUnits="userSpaceOnUse">
      <stop offset="0" stop-color="#1A73E8"/>
      <stop offset="0.55" stop-color="#4F46E5"/>
      <stop offset="1" stop-color="#0F766E"/>
    </linearGradient>
    <linearGradient id="gu-star" x1="18" y1="16" x2="48" y2="48" gradientUnits="userSpaceOnUse">
      <stop offset="0" stop-color="#FFFFFF"/>
      <stop offset="1" stop-color="#DBEAFE"/>
    </linearGradient>
  </defs>
  <rect x="4" y="4" width="56" height="56" rx="16" fill="url(#gu-bg)"/>
  <path d="M32 13C33.4 23.2 40.8 30.6 51 32C40.8 33.4 33.4 40.8 32 51C30.6 40.8 23.2 33.4 13 32C23.2 30.6 30.6 23.2 32 13Z" fill="url(#gu-star)"/>
  <circle cx="46.5" cy="17.5" r="3" fill="#A7F3D0"/>
</svg>`

func pluginLogoDataURI() string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(googleUltraLogoSVG))
}
