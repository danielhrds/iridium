<p align="center"><img src="docs/logo.png" width="110" alt="iridium"></p>

# iridium

Editor de vídeo offline e não destrutivo para Windows 11 x64 escrito em Go e Dear ImGui. Feito para abrir gravações grandes rápido, cortar ou juntar trechos, mixar faixas de áudio, recortar e exportar com cópia sem perdas, encode por GPU ou tamanho máximo de arquivo.

**Ler em:** [English](README.md) · Português (Brasil)

<p align="center"><img src="docs/screenshots/main.png" alt="Janela principal do iridium com visualizador, inspetor e timeline multifaixa"></p>

<sub>Janela em 1440×900 exibindo um clipe com duas faixas de áudio e um WAV importado, overlay de recorte ativo, hachura de mudo por clipe e selo de ganho +4 dB.</sub>

## Recursos

- **Timeline:** corte (`S`), seleção de intervalo, remoção (`Del` / `Backspace`), ajuste de bordas (trim), reordenação de clipes e desfazer/refazer (`Ctrl+Z` / `Ctrl+Y`). Projetos salvam em `.irid` e mantêm o arquivo original intacto.
- **Modos de exportação:** stream copy sem perdas em keyframes, recodificação exata por quadro para cortes livres e edições visuais, e exportação híbrida que copia o vídeo enquanto recodifica o áudio editado.
- **Tamanho e FPS:** limites de tamanho de arquivo (20, 50, 200, 500 MB ou personalizado) com duas passadas e conferência final em bytes, além de saída no FPS original ou em 24, 30, 60 ou 120 fps.
- **Encode por GPU:** AMD AMF (H.264, HEVC, AV1) e NVIDIA NVENC. Sempre que a decodificação do preview ou o encode da exportação cai para CPU, a interface mostra o aviso.
- **Faixas de áudio:** faixas embutidas e importadas separadas, com ganho por faixa e por clipe, mudo, solo, destaque de faixa, deslocamento negativo de início e formas de onda Peak + RMS enviadas em lote na GPU.
- **Transformações e PNG:** overlay interativo de recorte com grade de terços, rotação de 90°, espelhamento horizontal/vertical, enquadramento Fit/Fill/Stretch e extração de quadro em PNG na resolução cheia. Preview e exportação usam o mesmo modelo geométrico e preservam a matriz e a faixa de cor da fonte.
- **Proxies de preview:** proxies HEVC sob demanda (Equilibrado GOP 15 ou Responsivo GOP 8) em cache em disco limitado para arraste suave e passo para trás em arquivos de GOP longo. A exportação sempre lê o arquivo original.
- **Fluxo de trabalho:** fila persistente de exportação, perfis `.veprofile` reutilizáveis, atalhos configuráveis, integração com o menu **Enviar para** do Windows e recuperação de perda de dispositivo D3D11.

## Notas de arquitetura

O preview (`libmpv` D3D11 render API), as miniaturas da timeline, as formas de onda e a interface Dear ImGui compartilham um único device D3D11 e desenham no mesmo passo, evitando HWNDs filhos e cópias de pixels pela RAM. As fontes usam DirectWrite nativo do Windows (`dwrite.dll`) ligado ao atlas dinâmico do Dear ImGui 1.93.

Quando nada muda, o loop de eventos fica em espera infinita (0% de CPU, zero acordadas periódicas) e pausa o desenho enquanto a janela está minimizada ou ocluída pelo DWM. A apresentação usa um swap chain flip-model waitable com latência de 1 quadro. As miniaturas dividem um único atlas D3D11 que começa em 32 células (1,76 MiB) e cresce sob demanda até 128, e todas as barras de forma de onda visíveis vão em uma única chamada cgo por quadro.

Durante o arraste na régua, parar o ponteiro por 100 ms dispara um seek exato antecipado para que a solta já mostre o quadro-alvo; retomar o arraste cancela esse seek em andamento. FFmpeg e ffprobe rodam como subprocessos gerenciados com cancelamento, limpeza por Job Object do Windows e publicação atômica de saída.

## Hardware e limitações

Testado em um Ryzen 7 5800XT com AMD Radeon RX 7600 no Windows 11.

| GPU | Decodificação no preview | Exportação (encode) |
| --- | --- | --- |
| AMD | **Testado** (D3D11VA; RX 7600) | **Testado** (AMF H.264, HEVC, AV1) |
| NVIDIA | D3D11VA (sem benchmark) | NVENC via detecção FFmpeg (sem benchmark) |
| CPU | Fallback em software com selo `CPU` | `libx264` / `libx265` (usado no limite rígido de tamanho) |

Limitações atuais:

- Interface gráfica apenas no Windows 11 x64. Os pacotes centrais de edição e exportação compilam e rodam testes no Linux, mas não há interface Linux.
- Exportações com limite rígido de tamanho rodam em duas passadas no `libx264` para garantir a conferência final em bytes abaixo do limite em MB.
- AV1 AMF com FPS da fonte fica bloqueado em exportações com vários trechos porque o grafo de filtros do FFmpeg descarta o FPS nominal; basta escolher um FPS explícito ou outro encoder.
- Em arquivos 1440p60 de GOP longo, o passo para trás e a solta imediata em movimento dependem da decodificação desde o keyframe anterior. Gerar um proxy de preview traz ambos para abaixo de 100 ms p95.
- NVIDIA NVENC, Intel QSV, pipeline HDR / 10 bits e monitores mistos com DPI diferente ainda não foram verificados em hardware.

## Desempenho

Medido em Ryzen 7 5800XT + Radeon RX 7600 (Windows 11, build otimizado):

| Métrica | Resultado |
| --- | --- |
| Abertura até janela interativa | 110,6 ms p95 (vazia), 112,9 ms p95 (com vídeo) |
| Em repouso (vazia, pausada, minimizada ou ocluída) | 0% CPU, 0 acordadas periódicas |
| Cadência em playback 1440p60 | 60,00 fps, 0 descartes; UI + submissão D3D11 em 465 µs p95 |
| Play / pausa até o quadro exibido (PresentMon 320 Hz) | 41,2 ms / 43,4 ms p95 |
| Passo para frente | 47,9 ms p95 (1440p60), 47,7 ms p95 (OBS 1080p60) |
| Passo para trás (proxy Equilibrado / Responsivo) | 47,5 ms / 29,8 ms p95 |
| Solta na régua após mirar, sem proxy (250 / 450 ms) | 212,4 / 4,1 ms p95 (1440p60), 94,1 / 4,2 ms p95 (OBS) |
| Memória em playback 1440p60 | 355,7 MiB private, 188,7 MiB VRAM (371,7 / 244,8 MiB com atlas completo) |
| 10 ciclos de abrir → tocar → exportar → fechar | handles estáveis a partir do ciclo 8 |

As tabelas completas, comparações A/B e matrizes de qualidade estão em [docs/benchmarks-pt-BR.md](docs/benchmarks-pt-BR.md).

## Como compilar

Requer Windows 11 x64, Go 1.27.3, w64devkit 2.10.1 (GCC 16.2.0) e cópias locais dos arquivos fixados do `cimgui-go`, headers do `libmpv` e `libmpv-2.dll`. Versões e hashes esperados ficam em `scripts/native-inputs.json`, `scripts/mpv-inputs.json` e `internal/playback/runtime.json`.

Na raiz do repositório, em PowerShell:

```powershell
$tools = @{
    GoExecutable       = '<caminho-para-go.exe>'
    ToolchainDirectory = '<caminho-para-w64devkit>'
}
.\scripts\native-deps.ps1 -BindingSource '<caminho-para-cimgui-go>'
.\scripts\native-deps.ps1 -WithMpv -MpvHeaderSource '<caminho-para-include/mpv>'
.\scripts\dev.ps1 build @tools -MpvDLL '<caminho-para-libmpv-2.dll>'
```

O build gera `bin\iridium.exe` (e `bin\media-tools.exe`) e copia `libmpv-2.dll` para `bin\`. Coloque `ffmpeg.exe` e `ffprobe.exe` em `bin\` e execute:

```powershell
.\bin\iridium.exe
.\bin\iridium.exe 'C:\Videos\clipe.mp4'
```

Execute os testes com `.\scripts\check.ps1 @tools`, ou use `-Quick` para formatação, vet e testes unitários sem fixtures de mídia.

## Licença

Licenciado sob a [GNU General Public License v3.0](LICENSE).

Os componentes e licenças de terceiros estão documentados em [`third_party/licenses/`](third_party/licenses/): `libmpv` (headers em ISC, runtime em GPLv2+/GPLv3), `FFmpeg` / `ffprobe` (LGPLv2.1+ / GPLv3 quando compilado com `libx264`/`libx265`), [Dear ImGui](https://github.com/ocornut/imgui) (MIT), [cimgui-go](https://github.com/AllenDang/cimgui-go) (MIT), [DM Sans](https://fonts.google.com/specimen/DM+Sans) e [DM Mono](https://fonts.google.com/specimen/DM+Mono) (SIL OFL 1.1) e ícones [Lucide](https://lucide.dev/) (ISC). Os binários não ficam versionados neste repositório.
