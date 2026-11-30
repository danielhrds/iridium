#pragma once

struct ImFontLoader;

namespace Iridium {

// Native Windows DirectWrite ImFontLoader for Dear ImGui 1.93 dynamic font
// atlases. Rasterizes embedded in-memory TTF/OTF fonts with grid-fitted
// TrueType hinting and grayscale anti-aliasing (no external libraries).
const ImFontLoader *GetDirectWriteFontLoader();

} // namespace Iridium
