// iridium_theme_windows.h — theme palette and dynamic font setup for Dear ImGui 1.93+.
// Fonts are loaded once from embedded memory without fixed glyph ranges; glyphs rasterize
// on demand and text scaling + DPI changes compose through FontScaleMain and FontScaleDpi.
#pragma once

#include <stdint.h>
#include <string.h>
#include "imgui.h"
#include "font_dwrite_windows.h"

namespace Iridium {

// DM Sans and DM Mono use unitsPerEm = 1000 with an (ascent - descent) line box
// of 992 + 310 = 1302 units. Scaling nominal pixel sizes by 1.302 keeps rendered
// cap height, CalcTextSize, and vertical centering consistent in Dear ImGui.
constexpr float CssFontMetricScale = 1302.0f / 1000.0f;

namespace Col {
    // Neutral base
    constexpr unsigned Bg           = 0x121313;
    constexpr unsigned Line         = 0x232625;
    constexpr unsigned LineSoft     = 0x262928;
    constexpr unsigned Field        = 0x1C1E1D;
    constexpr unsigned Button       = 0x1F2120;
    constexpr unsigned ButtonHover  = 0x272A28;
    constexpr unsigned ButtonActive = 0x2E3130;
    constexpr unsigned ViewerBg     = 0x090A0A;
    constexpr unsigned SliderTrack  = 0x333634;

    // Text — always neutral
    constexpr unsigned Text         = 0xECEEED;
    constexpr unsigned TextMuted    = 0x9FA5A2;
    constexpr unsigned TextDim      = 0x7D8380;
    constexpr unsigned TextFaint    = 0x6F7572;
    constexpr unsigned Tick         = 0x4A4E4C;

    // Accent (emerald) — primary action and active state only
    constexpr unsigned Accent       = 0x34C27A;
    constexpr unsigned AccentHover  = 0x45D08A;
    constexpr unsigned AccentActive = 0x2BA867;
    constexpr unsigned AccentText   = 0x06140C;
    constexpr unsigned AccentDark   = 0x1F7A4B;
    constexpr unsigned Warn         = 0xE0B43A;

    // Track colors: waveform stroke / clip body
    constexpr unsigned A1Wave = 0x3FBF83, A1Body = 0x163626;
    constexpr unsigned A2Wave = 0x5AA9D4, A2Body = 0x16303D;
    constexpr unsigned M1Wave = 0x8B63C9, M1Body = 0x2E2340;
    constexpr unsigned V1Chip = 0x6F7572;
    constexpr unsigned ExtraWave[] = { 0x8B63C9, 0xC98A3F, 0x4FB3B0, 0xC9607A, 0x7C8CE0 };
}

inline ImVec4 V4(unsigned rgb, float a = 1.0f) {
    return ImVec4(
        ((rgb >> 16) & 0xFF) / 255.0f,
        ((rgb >> 8) & 0xFF) / 255.0f,
        (rgb & 0xFF) / 255.0f,
        a
    );
}

inline ImU32 U32(unsigned rgb, float a = 1.0f) {
    return ImGui::ColorConvertFloat4ToU32(V4(rgb, a));
}

struct Fonts {
    ImFont *ui      = nullptr; // DM Sans Regular 13 px + Lucide icons
    ImFont *uiBold  = nullptr; // DM Sans SemiBold 13 px + Lucide icons
    ImFont *small   = nullptr; // DM Sans Medium 11 px
    ImFont *mono    = nullptr; // DM Mono Regular 11 px
    ImFont *monoBig = nullptr; // DM Mono Medium 17 px
};

inline Fonts g_fonts;

inline void ResetFonts() {
    g_fonts = Fonts{};
}

// Copies bytes into ImGui-managed memory so no Go pointer outlives the cgo call,
// and the atlas deterministically frees the buffer on DestroyContext().
inline ImFont *AddFontCopy(ImFontAtlas *atlas, const void *data, int size, float sizePixels, const ImFontConfig &cfg) {
    if (!atlas || !data || size <= 0) return nullptr;
    void *copy = ImGui::MemAlloc(static_cast<size_t>(size));
    if (!copy) return nullptr;
    memcpy(copy, data, static_cast<size_t>(size));
    ImFontConfig owned = cfg;
    owned.FontDataOwnedByAtlas = true;
    return atlas->AddFontFromMemoryTTF(copy, size, sizePixels, &owned, nullptr);
}

struct FontBlobs {
    const void *sansRegular;  int sansRegularSize;
    const void *sansSemiBold; int sansSemiBoldSize;
    const void *sansMedium;   int sansMediumSize;
    const void *monoRegular;  int monoRegularSize;
    const void *monoMedium;   int monoMediumSize;
    const void *lucide;       int lucideSize;
};

inline bool LoadFonts(const FontBlobs &blobs) {
    ImGuiIO &io = ImGui::GetIO();
    io.Fonts->Clear();
    io.Fonts->SetFontLoader(GetDirectWriteFontLoader());
    ResetFonts();

    ImFontConfig cfg;
    cfg.PixelSnapH = true;

    ImFontConfig merge = cfg;
    merge.MergeMode = true;
    merge.GlyphMinAdvanceX = 14.0f;
    merge.GlyphOffset.y = 1.5f;

    g_fonts.ui = AddFontCopy(io.Fonts, blobs.sansRegular, blobs.sansRegularSize, 13.0f * CssFontMetricScale, cfg);
    if (!g_fonts.ui) return false;
    if (!AddFontCopy(io.Fonts, blobs.lucide, blobs.lucideSize, 14.0f, merge)) return false;

    g_fonts.uiBold = AddFontCopy(io.Fonts, blobs.sansSemiBold, blobs.sansSemiBoldSize, 13.0f * CssFontMetricScale, cfg);
    if (!g_fonts.uiBold) return false;
    if (!AddFontCopy(io.Fonts, blobs.lucide, blobs.lucideSize, 14.0f, merge)) return false;

    g_fonts.small = AddFontCopy(io.Fonts, blobs.sansMedium, blobs.sansMediumSize, 11.0f * CssFontMetricScale, cfg);
    if (!g_fonts.small) return false;

    g_fonts.mono = AddFontCopy(io.Fonts, blobs.monoRegular, blobs.monoRegularSize, 11.0f * CssFontMetricScale, cfg);
    if (!g_fonts.mono) return false;

    g_fonts.monoBig = AddFontCopy(io.Fonts, blobs.monoMedium, blobs.monoMediumSize, 17.0f * CssFontMetricScale, cfg);
    if (!g_fonts.monoBig) return false;

    io.FontDefault = g_fonts.ui;
    return true;
}

inline void ApplyTheme(float dpiScale = 1.0f) {
    ImGuiStyle &s = ImGui::GetStyle();
    s = ImGuiStyle();

    // "Fino" geometry: square windows, 1 px area dividers, 3 px controls.
    s.WindowRounding          = 0.0f;
    s.ChildRounding           = 0.0f;
    s.PopupRounding           = 4.0f;
    s.FrameRounding           = 3.0f;
    s.GrabRounding            = 6.0f;
    s.TabRounding             = 0.0f;
    s.ScrollbarRounding       = 3.0f;
    s.WindowBorderSize        = 0.0f;
    s.ChildBorderSize         = 1.0f;
    s.PopupBorderSize         = 1.0f;
    s.FrameBorderSize         = 0.0f;
    s.TabBorderSize           = 0.0f;
    s.TabBarBorderSize        = 1.0f;
    s.DockingSeparatorSize    = 1.0f;

    s.WindowPadding           = ImVec2(14.0f, 12.0f);
    s.FramePadding            = ImVec2(10.0f, 6.0f);
    s.CellPadding             = ImVec2(8.0f, 5.0f);
    s.ItemSpacing             = ImVec2(8.0f, 8.0f);
    s.ItemInnerSpacing        = ImVec2(6.0f, 4.0f);
    s.IndentSpacing           = 14.0f;
    s.ScrollbarSize           = 10.0f;
    s.GrabMinSize             = 12.0f;
    s.WindowTitleAlign        = ImVec2(0.0f, 0.5f);
    s.SeparatorTextBorderSize = 1.0f;
    s.SeparatorTextPadding    = ImVec2(0.0f, 4.0f);

    ImVec4 *c = s.Colors;
    c[ImGuiCol_Text]                      = V4(Col::Text);
    c[ImGuiCol_TextDisabled]              = V4(Col::TextDim);
    c[ImGuiCol_WindowBg]                  = V4(Col::Bg);
    c[ImGuiCol_ChildBg]                   = V4(Col::Bg, 0.0f);
    c[ImGuiCol_PopupBg]                   = V4(0x181A19);
    c[ImGuiCol_Border]                    = V4(Col::Line);
    c[ImGuiCol_BorderShadow]              = V4(0, 0.0f);
    c[ImGuiCol_FrameBg]                   = V4(Col::Field);
    c[ImGuiCol_FrameBgHovered]            = V4(0x232524);
    c[ImGuiCol_FrameBgActive]             = V4(0x2A2D2B);
    c[ImGuiCol_TitleBg]                   = V4(Col::Bg);
    c[ImGuiCol_TitleBgActive]             = V4(Col::Bg);
    c[ImGuiCol_TitleBgCollapsed]          = V4(Col::Bg);
    c[ImGuiCol_MenuBarBg]                 = V4(Col::Bg);
    c[ImGuiCol_ScrollbarBg]               = V4(Col::Bg, 0.0f);
    c[ImGuiCol_ScrollbarGrab]             = V4(0x2E3130);
    c[ImGuiCol_ScrollbarGrabHovered]      = V4(0x3A3E3C);
    c[ImGuiCol_ScrollbarGrabActive]       = V4(0x464A48);
    c[ImGuiCol_CheckMark]                 = V4(Col::Accent);
    c[ImGuiCol_SliderGrab]                = V4(Col::Text);
    c[ImGuiCol_SliderGrabActive]          = V4(0xFFFFFF);
    c[ImGuiCol_Button]                    = V4(Col::Button);
    c[ImGuiCol_ButtonHovered]             = V4(Col::ButtonHover);
    c[ImGuiCol_ButtonActive]              = V4(Col::ButtonActive);
    c[ImGuiCol_Header]                    = V4(Col::Field);
    c[ImGuiCol_HeaderHovered]             = V4(0x232524);
    c[ImGuiCol_HeaderActive]              = V4(0x2A2D2B);
    c[ImGuiCol_Separator]                 = V4(Col::Line);
    c[ImGuiCol_SeparatorHovered]          = V4(Col::Accent, 0.6f);
    c[ImGuiCol_SeparatorActive]           = V4(Col::Accent);
    c[ImGuiCol_ResizeGrip]                = V4(0, 0.0f);
    c[ImGuiCol_ResizeGripHovered]         = V4(Col::Accent, 0.6f);
    c[ImGuiCol_ResizeGripActive]          = V4(Col::Accent);
    c[ImGuiCol_Tab]                       = V4(Col::Bg);
    c[ImGuiCol_TabHovered]                = V4(Col::Field);
    c[ImGuiCol_TabSelected]               = V4(Col::Bg);
    c[ImGuiCol_TabSelectedOverline]       = V4(Col::Accent);
    c[ImGuiCol_TabDimmed]                 = V4(Col::Bg);
    c[ImGuiCol_TabDimmedSelected]         = V4(Col::Bg);
    c[ImGuiCol_TabDimmedSelectedOverline] = V4(Col::Line);
    c[ImGuiCol_DockingPreview]            = V4(Col::Accent, 0.35f);
    c[ImGuiCol_DockingEmptyBg]            = V4(Col::Bg);
    c[ImGuiCol_PlotLines]                 = V4(Col::TextMuted);
    c[ImGuiCol_PlotHistogram]             = V4(Col::Accent);
    c[ImGuiCol_TableHeaderBg]             = V4(0x161817);
    c[ImGuiCol_TableBorderStrong]         = V4(Col::Line);
    c[ImGuiCol_TableBorderLight]          = V4(0x1C1E1D);
    c[ImGuiCol_TableRowBg]                = V4(0, 0.0f);
    c[ImGuiCol_TableRowBgAlt]             = V4(0xFFFFFF, 0.02f);
    c[ImGuiCol_TextSelectedBg]            = V4(Col::Accent, 0.30f);
    c[ImGuiCol_DragDropTarget]            = V4(Col::Accent);
    c[ImGuiCol_NavCursor]                 = V4(Col::Accent);
    c[ImGuiCol_ModalWindowDimBg]          = V4(0x000000, 0.55f);

    s.ScaleAllSizes(dpiScale);
    s.FontSizeBase = 13.0f * CssFontMetricScale;
    s.FontScaleDpi = dpiScale;
}

inline bool AccentButton(const char *label, ImVec2 size = ImVec2(0, 0)) {
    ImGui::PushStyleColor(ImGuiCol_Button,        V4(Col::Accent));
    ImGui::PushStyleColor(ImGuiCol_ButtonHovered, V4(Col::AccentHover));
    ImGui::PushStyleColor(ImGuiCol_ButtonActive,  V4(Col::AccentActive));
    ImGui::PushStyleColor(ImGuiCol_Text,          V4(Col::AccentText));
    ImGui::PushFont(g_fonts.uiBold, 13.0f * CssFontMetricScale);
    bool pressed = ImGui::Button(label, size);
    ImGui::PopFont();
    ImGui::PopStyleColor(4);
    return pressed;
}

inline void DrawLogo(ImDrawList *dl, ImVec2 pos, float size, bool onGreen = false) {
    if (!dl || size <= 0.0f) return;
    float k = size / 64.0f;
    auto P = [&](float x, float y) { return ImVec2(pos.x + x * k, pos.y + y * k); };
    ImU32 top = onGreen ? U32(0x0D1912) : U32(Col::Accent);
    ImU32 bot = onGreen ? U32(0x1C5638) : U32(Col::AccentDark);
    dl->AddTriangleFilled(P(18, 8),  P(54, 30), P(18, 36), top);
    dl->AddTriangleFilled(P(16, 40), P(52, 34), P(16, 56), bot);
}

} // namespace Iridium
