#include "startmenu_windows.h"
#include <windows.h>
#include <shlobj.h>
#include <shlwapi.h>
#include <cwchar>

// The description marks shortcuts this package owns; anything else in the folder is left alone.
static constexpr wchar_t owner[] = L"Iridium video editor";

struct apartment {
    HRESULT result = CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE);
    ~apartment() { if (SUCCEEDED(result)) CoUninitialize(); }
};

extern "C" long startmenu_folder(wchar_t **path, size_t *length) {
    apartment com;
    if (FAILED(com.result)) return com.result;
    // Per-user Start Menu\Programs: no elevation, indexed by Windows Search.
    HRESULT result = SHGetKnownFolderPath(FOLDERID_Programs, 0, nullptr, path);
    if (SUCCEEDED(result)) *length = wcslen(*path);
    return result;
}

extern "C" void startmenu_free(wchar_t *path) { CoTaskMemFree(path); }

extern "C" long startmenu_write(const wchar_t *path, const wchar_t *exe, const wchar_t *directory) {
    apartment com;
    if (FAILED(com.result)) return com.result;
    IShellLinkW *link = nullptr;
    IPersistFile *file = nullptr;
    HRESULT result = CoCreateInstance(CLSID_ShellLink, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&link));
    if (SUCCEEDED(result)) result = link->SetPath(exe);
    if (SUCCEEDED(result)) result = link->SetWorkingDirectory(directory);
    if (SUCCEEDED(result)) result = link->SetIconLocation(exe, 0);
    if (SUCCEEDED(result)) result = link->SetDescription(owner);
    if (SUCCEEDED(result)) result = link->QueryInterface(IID_PPV_ARGS(&file));
    if (SUCCEEDED(result)) result = file->Save(path, FALSE);
    if (file) file->Release();
    if (link) link->Release();
    return result;
}

// read_link loads the shortcut behind handle. It returns S_FALSE when the file is not a regular
// shortcut owned by this package, and copies its target into target when it is.
static HRESULT read_link(HANDLE handle, wchar_t *target, size_t capacity) {
    BY_HANDLE_FILE_INFORMATION info = {};
    if (!GetFileInformationByHandle(handle, &info)) return HRESULT_FROM_WIN32(GetLastError());
    constexpr DWORD forbidden = FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT;
    BYTE contents[16384];
    if ((info.dwFileAttributes & forbidden) || info.nNumberOfLinks != 1 || info.nFileSizeHigh ||
        !info.nFileSizeLow || info.nFileSizeLow > sizeof(contents))
        return S_FALSE;
    DWORD length = 0;
    if (!ReadFile(handle, contents, info.nFileSizeLow, &length, nullptr)) return HRESULT_FROM_WIN32(GetLastError());
    if (length != info.nFileSizeLow) return S_FALSE;
    IStream *stream = SHCreateMemStream(contents, length);
    if (!stream) return E_OUTOFMEMORY;
    IShellLinkW *link = nullptr;
    IPersistStream *file = nullptr;
    HRESULT result = CoCreateInstance(CLSID_ShellLink, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&link));
    if (SUCCEEDED(result)) result = link->QueryInterface(IID_PPV_ARGS(&file));
    if (SUCCEEDED(result) && FAILED(file->Load(stream))) result = S_FALSE;
    if (result == S_OK) {
        wchar_t description[128] = {};
        if (FAILED(link->GetDescription(description, 128)) || wcscmp(description, owner)) result = S_FALSE;
    }
    if (result == S_OK && target) {
        target[0] = 0;
        if (link->GetPath(target, int(capacity), nullptr, SLGP_RAWPATH) != S_OK) target[0] = 0;
    }
    if (file) file->Release();
    if (link) link->Release();
    stream->Release();
    return result;
}

extern "C" long startmenu_read(const wchar_t *path, wchar_t *target, size_t capacity) {
    apartment com;
    if (FAILED(com.result)) return com.result;
    HANDLE handle = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING,
                                FILE_FLAG_OPEN_REPARSE_POINT, nullptr);
    if (handle == INVALID_HANDLE_VALUE) return HRESULT_FROM_WIN32(GetLastError());
    HRESULT result = read_link(handle, target, capacity);
    CloseHandle(handle);
    return result;
}

extern "C" long startmenu_remove(const wchar_t *path) {
    apartment com;
    if (FAILED(com.result)) return com.result;
    HANDLE handle = CreateFileW(path, GENERIC_READ | DELETE, FILE_SHARE_READ, nullptr, OPEN_EXISTING,
                                FILE_FLAG_OPEN_REPARSE_POINT, nullptr);
    if (handle == INVALID_HANDLE_VALUE) return HRESULT_FROM_WIN32(GetLastError());
    HRESULT result = read_link(handle, nullptr, 0);
    if (result == S_OK) {
        // Verify and remove the same file while excluding writers and renames.
        FILE_DISPOSITION_INFO disposition = {TRUE};
        if (!SetFileInformationByHandle(handle, FileDispositionInfo, &disposition, sizeof(disposition)))
            result = HRESULT_FROM_WIN32(GetLastError());
    }
    CloseHandle(handle);
    return result;
}
