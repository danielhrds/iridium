#include "font_dwrite_windows.h"
#include "imgui.h"
#include "imgui_internal.h"
#include <windows.h>
#include <dwrite_2.h>
#include <atomic>
#include <math.h>
#include <stdint.h>
#include <string.h>

namespace Iridium {
namespace {

struct MemFontKey {
    const void *data;
    UINT32 size;
};

class MemFontFileStream final : public IDWriteFontFileStream {
public:
    MemFontFileStream(const void *data, UINT32 size)
        : ref_(1), data_(static_cast<const uint8_t *>(data)), size_(size) {}

    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void **ppv) override {
        if (!ppv) return E_POINTER;
        if (riid == __uuidof(IUnknown) || riid == __uuidof(IDWriteFontFileStream)) {
            *ppv = static_cast<IDWriteFontFileStream *>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    ULONG STDMETHODCALLTYPE AddRef() override { return ref_.fetch_add(1) + 1; }
    ULONG STDMETHODCALLTYPE Release() override {
        ULONG n = ref_.fetch_sub(1) - 1;
        if (n == 0) delete this;
        return n;
    }

    HRESULT STDMETHODCALLTYPE ReadFileFragment(
        const void **fragmentStart, UINT64 fileOffset, UINT64 fragmentSize, void **fragmentContext) override {
        if (!fragmentStart || !fragmentContext) return E_POINTER;
        if (fileOffset > size_ || fragmentSize > size_ - fileOffset) {
            *fragmentStart = nullptr;
            *fragmentContext = nullptr;
            return E_FAIL;
        }
        *fragmentStart = data_ + fileOffset;
        *fragmentContext = nullptr;
        return S_OK;
    }
    void STDMETHODCALLTYPE ReleaseFileFragment(void *) override {}
    HRESULT STDMETHODCALLTYPE GetFileSize(UINT64 *fileSize) override {
        if (!fileSize) return E_POINTER;
        *fileSize = size_;
        return S_OK;
    }
    HRESULT STDMETHODCALLTYPE GetLastWriteTime(UINT64 *lastWriteTime) override {
        if (!lastWriteTime) return E_POINTER;
        *lastWriteTime = 0;
        return S_OK;
    }

private:
    std::atomic<ULONG> ref_;
    const uint8_t *data_;
    UINT32 size_;
};

class MemFontFileLoader final : public IDWriteFontFileLoader {
public:
    MemFontFileLoader() : ref_(1) {}

    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void **ppv) override {
        if (!ppv) return E_POINTER;
        if (riid == __uuidof(IUnknown) || riid == __uuidof(IDWriteFontFileLoader)) {
            *ppv = static_cast<IDWriteFontFileLoader *>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }
    ULONG STDMETHODCALLTYPE AddRef() override { return ref_.fetch_add(1) + 1; }
    ULONG STDMETHODCALLTYPE Release() override {
        ULONG n = ref_.fetch_sub(1) - 1;
        if (n == 0) delete this;
        return n;
    }

    HRESULT STDMETHODCALLTYPE CreateStreamFromKey(
        const void *key, UINT32 keySize, IDWriteFontFileStream **fontFileStream) override {
        if (!key || keySize != sizeof(MemFontKey) || !fontFileStream) return E_INVALIDARG;
        MemFontKey k;
        memcpy(&k, key, sizeof(k));
        if (!k.data || k.size == 0) return E_INVALIDARG;
        *fontFileStream = new MemFontFileStream(k.data, k.size);
        return S_OK;
    }

private:
    std::atomic<ULONG> ref_;
};

struct DWriteAtlasData {
    IDWriteFactory *factory = nullptr;
    IDWriteFactory2 *factory2 = nullptr;
    MemFontFileLoader *fileLoader = nullptr;
    uint8_t gammaLUT[256] = {};
};

struct DWriteSrcData {
    IDWriteFontFile *fontFile = nullptr;
    IDWriteFontFace *fontFace = nullptr;
    DWRITE_FONT_METRICS metrics = {};
};

struct DWriteBakedSrcData {
    float fontEmSize;
    float designToPx;
    float ascentPx;
    float invDensity;
    float sizeRatio;
};

// Light-on-dark gamma compensation for sRGB alpha blending into UNORM backbuffers.
// DirectWrite produces linear coverage; applying a gentle ~1/1.35 curve keeps thin
// 1 px stems crisp and evenly weighted on #121313 backgrounds without bloating edges.
void InitGammaLUT(uint8_t lut[256]) {
    lut[0] = 0;
    lut[255] = 255;
    for (int i = 1; i < 255; ++i) {
        double c = static_cast<double>(i) / 255.0;
        double g = pow(c, 1.0 / 1.35);
        int v = static_cast<int>(g * 255.0 + 0.5);
        if (v < 0) v = 0;
        if (v > 255) v = 255;
        lut[i] = static_cast<uint8_t>(v);
    }
}

bool DWriteLoaderInit(ImFontAtlas *atlas) {
    if (!atlas) return false;
    auto *ad = new DWriteAtlasData();
    InitGammaLUT(ad->gammaLUT);
    HRESULT hr = DWriteCreateFactory(
        DWRITE_FACTORY_TYPE_SHARED,
        __uuidof(IDWriteFactory),
        reinterpret_cast<IUnknown **>(&ad->factory));
    if (FAILED(hr) || !ad->factory) {
        delete ad;
        return false;
    }
    ad->factory->QueryInterface(__uuidof(IDWriteFactory2), reinterpret_cast<void **>(&ad->factory2));
    ad->fileLoader = new MemFontFileLoader();
    hr = ad->factory->RegisterFontFileLoader(ad->fileLoader);
    if (FAILED(hr)) {
        ad->fileLoader->Release();
        if (ad->factory2) ad->factory2->Release();
        ad->factory->Release();
        delete ad;
        return false;
    }
    atlas->FontLoaderData = ad;
    return true;
}

void DWriteLoaderShutdown(ImFontAtlas *atlas) {
    if (!atlas || !atlas->FontLoaderData) return;
    auto *ad = static_cast<DWriteAtlasData *>(atlas->FontLoaderData);
    if (ad->factory && ad->fileLoader) {
        ad->factory->UnregisterFontFileLoader(ad->fileLoader);
    }
    if (ad->fileLoader) ad->fileLoader->Release();
    if (ad->factory2) ad->factory2->Release();
    if (ad->factory) ad->factory->Release();
    delete ad;
    atlas->FontLoaderData = nullptr;
}

bool DWriteFontSrcInit(ImFontAtlas *atlas, ImFontConfig *src) {
    if (!atlas || !src || !atlas->FontLoaderData || !src->FontData || src->FontDataSize <= 0) return false;
    auto *ad = static_cast<DWriteAtlasData *>(atlas->FontLoaderData);
    auto *sd = new DWriteSrcData();

    MemFontKey key = {src->FontData, static_cast<UINT32>(src->FontDataSize)};
    HRESULT hr = ad->factory->CreateCustomFontFileReference(&key, sizeof(key), ad->fileLoader, &sd->fontFile);
    if (FAILED(hr) || !sd->fontFile) {
        delete sd;
        return false;
    }
    IDWriteFontFile *files[1] = {sd->fontFile};
    hr = ad->factory->CreateFontFace(
        DWRITE_FONT_FACE_TYPE_TRUETYPE, 1, files, src->FontNo, DWRITE_FONT_SIMULATIONS_NONE, &sd->fontFace);
    if (FAILED(hr) || !sd->fontFace) {
        hr = ad->factory->CreateFontFace(
            DWRITE_FONT_FACE_TYPE_CFF, 1, files, src->FontNo, DWRITE_FONT_SIMULATIONS_NONE, &sd->fontFace);
    }
    if (FAILED(hr) || !sd->fontFace) {
        sd->fontFile->Release();
        delete sd;
        return false;
    }
    sd->fontFace->GetMetrics(&sd->metrics);
    if (sd->metrics.designUnitsPerEm == 0 || (sd->metrics.ascent + sd->metrics.descent) == 0) {
        sd->fontFace->Release();
        sd->fontFile->Release();
        delete sd;
        return false;
    }
    src->FontLoaderData = sd;
    return true;
}

void DWriteFontSrcDestroy(ImFontAtlas *, ImFontConfig *src) {
    if (!src || !src->FontLoaderData) return;
    auto *sd = static_cast<DWriteSrcData *>(src->FontLoaderData);
    if (sd->fontFace) sd->fontFace->Release();
    if (sd->fontFile) sd->fontFile->Release();
    delete sd;
    src->FontLoaderData = nullptr;
}

bool DWriteFontSrcContainsGlyph(ImFontAtlas *, ImFontConfig *src, ImWchar codepoint) {
    if (!src || !src->FontLoaderData) return false;
    auto *sd = static_cast<DWriteSrcData *>(src->FontLoaderData);
    UINT32 cp = static_cast<UINT32>(codepoint);
    UINT16 idx = 0;
    if (FAILED(sd->fontFace->GetGlyphIndices(&cp, 1, &idx))) return false;
    return idx != 0;
}

bool DWriteFontBakedInit(ImFontAtlas *, ImFontConfig *src, ImFontBaked *baked, void *loader_data_for_baked_src) {
    if (!src || !src->FontLoaderData || !baked || !loader_data_for_baked_src) return false;
    auto *sd = static_cast<DWriteSrcData *>(src->FontLoaderData);
    auto *bd = static_cast<DWriteBakedSrcData *>(loader_data_for_baked_src);

    float density = baked->RasterizerDensity > 0.0f ? baked->RasterizerDensity : 1.0f;
    float refSize = src->SizePixels;
    if (src->MergeMode && src->DstFont && src->DstFont->Sources.Size > 0 && src->DstFont->Sources[0]->SizePixels > 0.0f) {
        refSize = src->DstFont->Sources[0]->SizePixels;
    }
    float sizeRatio = (refSize > 0.0f) ? (baked->Size / refSize) : 1.0f;
    float targetLinePx = src->MergeMode && src->SizePixels > 0.0f
        ? (src->SizePixels * sizeRatio)
        : baked->Size;
    if (src->ExtraSizeScale > 0.0f) {
        targetLinePx *= src->ExtraSizeScale;
    }

    float upm = static_cast<float>(sd->metrics.designUnitsPerEm);
    float span = static_cast<float>(sd->metrics.ascent) + static_cast<float>(sd->metrics.descent);
    float fontEmSize = (targetLinePx * density) * (upm / span);
    float designToPx = fontEmSize / upm;

    if (!src->MergeMode) {
        float asc = floorf((static_cast<float>(sd->metrics.ascent) * designToPx) / density + 0.5f);
        float desc = -floorf((static_cast<float>(sd->metrics.descent) * designToPx) / density + 0.5f);
        baked->Ascent = asc;
        baked->Descent = desc;
    }

    bd->fontEmSize = fontEmSize;
    bd->designToPx = designToPx;
    bd->ascentPx = floorf(baked->Ascent * density + 0.5f);
    bd->invDensity = 1.0f / density;
    bd->sizeRatio = sizeRatio;
    return true;
}

void DWriteFontBakedDestroy(ImFontAtlas *, ImFontConfig *, ImFontBaked *, void *) {}

bool DWriteFontBakedLoadGlyph(
    ImFontAtlas *atlas, ImFontConfig *src, ImFontBaked *baked, void *loader_data_for_baked_src,
    ImWchar codepoint, ImFontGlyph *out_glyph, float *out_advance_x) {
    if (!atlas || !atlas->FontLoaderData || !src || !src->FontLoaderData || !baked || !loader_data_for_baked_src) {
        return false;
    }
    auto *ad = static_cast<DWriteAtlasData *>(atlas->FontLoaderData);
    auto *sd = static_cast<DWriteSrcData *>(src->FontLoaderData);
    auto *bd = static_cast<DWriteBakedSrcData *>(loader_data_for_baked_src);

    UINT32 cp = static_cast<UINT32>(codepoint);
    UINT16 glyphIndex = 0;
    if (FAILED(sd->fontFace->GetGlyphIndices(&cp, 1, &glyphIndex)) || glyphIndex == 0) {
        return false;
    }

    DWRITE_GLYPH_METRICS gm = {};
    if (FAILED(sd->fontFace->GetDesignGlyphMetrics(&glyphIndex, 1, &gm, FALSE))) {
        return false;
    }

    float advanceX = static_cast<float>(gm.advanceWidth) * bd->designToPx * bd->invDensity;
    float minAdv = src->GlyphMinAdvanceX * bd->sizeRatio;
    float maxAdv = src->GlyphMaxAdvanceX * bd->sizeRatio;
    float centerOffsetX = 0.0f;
    if (minAdv > 0.0f && advanceX < minAdv) {
        centerOffsetX = floorf((minAdv - advanceX) * 0.5f + 0.5f);
        advanceX = minAdv;
    }
    if (maxAdv > 0.0f && advanceX > maxAdv) {
        advanceX = maxAdv;
    }
    advanceX += src->GlyphExtraAdvanceX;
    if (src->PixelSnapH) {
        advanceX = floorf(advanceX + 0.5f);
    }
    if (out_advance_x) {
        *out_advance_x = advanceX;
    }
    if (!out_glyph) {
        return true;
    }

    out_glyph->Codepoint = codepoint;
    out_glyph->AdvanceX = advanceX;
    out_glyph->Visible = 0;
    out_glyph->Colored = 0;
    out_glyph->PackId = -1;

    FLOAT glyphAdvance = 0.0f;
    DWRITE_GLYPH_OFFSET glyphOffset = {0.0f, 0.0f};
    DWRITE_GLYPH_RUN run = {};
    run.fontFace = sd->fontFace;
    run.fontEmSize = bd->fontEmSize;
    run.glyphCount = 1;
    run.glyphIndices = &glyphIndex;
    run.glyphAdvances = &glyphAdvance;
    run.glyphOffsets = &glyphOffset;

    IDWriteGlyphRunAnalysis *analysis = nullptr;
    DWRITE_TEXTURE_TYPE texType = DWRITE_TEXTURE_ALIASED_1x1;
    HRESULT hr = E_FAIL;
    if (ad->factory2) {
        // DirectWrite 2 grayscale AA with grid fitting writes 8-bit grayscale
        // coverage directly into DWRITE_TEXTURE_ALIASED_1x1 (1 byte/pixel).
        hr = ad->factory2->CreateGlyphRunAnalysis(
            &run,
            nullptr,
            DWRITE_RENDERING_MODE_NATURAL_SYMMETRIC,
            DWRITE_MEASURING_MODE_NATURAL,
            DWRITE_GRID_FIT_MODE_ENABLED,
            DWRITE_TEXT_ANTIALIAS_MODE_GRAYSCALE,
            0.0f,
            0.0f,
            &analysis);
    }
    if (FAILED(hr) || !analysis) {
        texType = DWRITE_TEXTURE_CLEARTYPE_3x1;
        hr = ad->factory->CreateGlyphRunAnalysis(
            &run,
            1.0f,
            nullptr,
            DWRITE_RENDERING_MODE_NATURAL_SYMMETRIC,
            DWRITE_MEASURING_MODE_NATURAL,
            0.0f,
            0.0f,
            &analysis);
    }
    if (FAILED(hr) || !analysis) {
        return true;
    }

    RECT bounds = {};
    hr = analysis->GetAlphaTextureBounds(texType, &bounds);
    int w = bounds.right - bounds.left;
    int h = bounds.bottom - bounds.top;
    if (FAILED(hr) || w <= 0 || h <= 0) {
        analysis->Release();
        return true;
    }

    const int alphaBytes = w * h;
    ImVector<unsigned char> &scratch = atlas->Builder->TempBuffer;
    const uint8_t *lut = ad->gammaLUT;
    unsigned char *alpha = nullptr;

    if (texType == DWRITE_TEXTURE_ALIASED_1x1) {
        scratch.resize(alphaBytes);
        alpha = scratch.Data;
        hr = analysis->CreateAlphaTexture(texType, &bounds, alpha, static_cast<UINT32>(alphaBytes));
        analysis->Release();
        if (FAILED(hr)) {
            return true;
        }
        for (int i = 0; i < alphaBytes; ++i) {
            alpha[i] = lut[alpha[i]];
        }
    } else {
        const int rgbBytes = alphaBytes * 3;
        scratch.resize(rgbBytes + alphaBytes);
        unsigned char *rgb = scratch.Data;
        alpha = scratch.Data + rgbBytes;
        hr = analysis->CreateAlphaTexture(texType, &bounds, rgb, static_cast<UINT32>(rgbBytes));
        analysis->Release();
        if (FAILED(hr)) {
            return true;
        }
        for (int i = 0; i < alphaBytes; ++i) {
            int cov = (static_cast<int>(rgb[i * 3 + 0]) + static_cast<int>(rgb[i * 3 + 1]) + static_cast<int>(rgb[i * 3 + 2]) + 1) / 3;
            alpha[i] = lut[cov];
        }
    }

    ImFontAtlasRectId packId = ImFontAtlasPackAddRect(atlas, w, h);
    if (packId == -1) {
        return false;
    }
    ImTextureRect *r = ImFontAtlasPackGetRect(atlas, packId);

    float offX = src->GlyphOffset.x * bd->sizeRatio + centerOffsetX;
    float offY = src->GlyphOffset.y * bd->sizeRatio;
    if (src->PixelSnapH) {
        offX = floorf(offX + 0.5f);
    }
    offY = floorf(offY + 0.5f);

    out_glyph->X0 = static_cast<float>(bounds.left) * bd->invDensity + offX;
    out_glyph->Y0 = (static_cast<float>(bounds.top) + bd->ascentPx) * bd->invDensity + offY;
    out_glyph->X1 = static_cast<float>(bounds.right) * bd->invDensity + offX;
    out_glyph->Y1 = (static_cast<float>(bounds.bottom) + bd->ascentPx) * bd->invDensity + offY;
    out_glyph->Visible = 1;
    out_glyph->PackId = packId;

    ImFontAtlasBakedSetFontGlyphBitmap(atlas, baked, src, out_glyph, r, alpha, ImTextureFormat_Alpha8, w);
    return true;
}

} // namespace

const ImFontLoader *GetDirectWriteFontLoader() {
    static ImFontLoader loader = []() {
        ImFontLoader l;
        l.Name = "DirectWrite";
        l.LoaderInit = DWriteLoaderInit;
        l.LoaderShutdown = DWriteLoaderShutdown;
        l.FontSrcInit = DWriteFontSrcInit;
        l.FontSrcDestroy = DWriteFontSrcDestroy;
        l.FontSrcContainsGlyph = DWriteFontSrcContainsGlyph;
        l.FontBakedInit = DWriteFontBakedInit;
        l.FontBakedDestroy = DWriteFontBakedDestroy;
        l.FontBakedLoadGlyph = DWriteFontBakedLoadGlyph;
        l.FontBakedSrcLoaderDataSize = sizeof(DWriteBakedSrcData);
        return l;
    }();
    return &loader;
}

} // namespace Iridium
