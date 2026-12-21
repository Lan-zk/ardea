// Package buildinfo names the program variant selected at build time.
package buildinfo

// ProductName is the user-visible window and application title of this build.
const ProductName = productName

// DataName separates development data from the installed application's data.
const DataName = dataName

// Development reports whether this binary was built with the dev tag.
const Development = development

// DockBadge is the label shown on the macOS Dock icon for development builds.
// Empty for release builds.
const DockBadge = dockBadge
