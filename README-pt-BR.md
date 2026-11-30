<p align="center"><img src="docs/logo.png" width="110" alt="iridium"></p>

# iridium

Editor de vídeo offline e não destrutivo para Windows 11 x64, escrito em Go com Dear ImGui. Abre um clipe, corta ou junta trechos, ajusta faixas de áudio ou recorte e exporta com cópia sem perdas, encoder por GPU ou tamanho máximo de arquivo — sem alterar o original.

> **Status:** em desenvolvimento ativo. Construído e medido em um Ryzen 7 5800XT com AMD Radeon RX 7600 no Windows 11. NVIDIA NVENC é detectado pelo FFmpeg, mas não foi medido nesta máquina (veja [Hardware](#hardware)).

**Ler em:** [English](README.md) · Português (Brasil)

## Recursos

- **Timeline não destrutiva.** Divida clipes (`S`), marque um intervalo, remova trechos (`Del` / `Backspace`), ajuste bordas (trim), reordene segmentos e desfaça/refaça (`Ctrl+Z` / `Ctrl+Y`). Projetos são salvos em `.irid`; a mídia original nunca é alterada.
- **Exportação sem perdas, precisa e híbrida.** Faz stream copy quando os keyframes permitem, recodifica para cortes exatos ou transformações, ou exporta em modo híbrido (vídeo copiado com áudio editado, identificado como tal).
- **Tamanho máximo e FPS de saída.** Escolha um limite em MB decimal (20, 50, 200, 500 MB ou personalizado) com duas passadas e verificação final em bytes. A taxa de quadros pode manter a da fonte ou converter para 24, 30, 60 ou 120 fps.
- **Encode por GPU sem fallback silencioso.** Detecta e valida por amostra AMD AMF (H.264, HEVC, AV1 balanced/quality) e NVIDIA NVENC. Sempre que o preview ou a exportação rodam em CPU, a interface avisa de forma visível.
- **Faixas de áudio embutidas e importadas.** Ganho por faixa e por clipe, mudo, solo, destaque de faixa, deslocamento negativo para áudios importados e formas de onda Peak + RMS desenhadas em um único lote na GPU.
- **Recorte, giro, espelho e quadros em PNG.** Overlay interativo de recorte com grade de terços, rotações de 90°, espelhamento horizontal/vertical e extração de quadro em PNG na resolução cheia. Preview e exportação compartilham um único modelo afim de geometria e respeitam matriz e faixa de cor da fonte.
- **Proxies de preview sob demanda.** Gera proxies HEVC AMF na resolução original (Equilibrado GOP 15 ou Responsivo GOP 8) em cache em disco limitado para arraste suave e passo para trás em mídia de GOP longo. A exportação sempre usa o arquivo original.
- **Fila de exportação, perfis e Enviar para do Windows.** Enfileire várias exportações com persistência, salve e compartilhe perfis `.veprofile`, personalize atalhos (`Espaço`, `←`/`→` ou `,`/`.`, `S`, `Del`) e instale atalhos no menu **Enviar para** do Explorador.
- **Recuperação de perda de GPU.** Detecta `DXGI_ERROR_DEVICE_REMOVED/RESET`, recria os recursos D3D11 e retoma do playhead; se a recuperação falhar, oferece salvar o projeto antes de fechar.

## Captura de tela

<p align="center"><img src="docs/screenshots/main.png" alt="Janela principal do iridium com visualizador, inspetor e timeline multifaixa"></p>

<sub>Janela principal em 1440×900 exibindo um clipe sintético de teste com duas faixas de áudio e um WAV importado, overlay de recorte ativo, hachura de mudo por clipe e selo de ganho +4 dB.</sub>

## Hardware

| GPU | Decodificação no preview | Exportação (encode) |
| --- | --- | --- |
| AMD | **Testado** (D3D11VA; RX 7600) | **Testado** (AMF H.264, HEVC, AV1) |
| NVIDIA | D3D11VA (não medido aqui) | NVENC via detecção FFmpeg (não medido aqui) |
| CPU | Fallback em software com selo `CPU` visível | `libx264` / `libx265` (usado no limite rígido de tamanho) |

## Limitações conhecidas

- **Interface apenas no Windows 11 x64.** Os pacotes centrais de edição e exportação compilam e passam testes no Linux, mas não há interface gráfica Linux.
- **Limite rígido de tamanho usa CPU.** Exportações com teto em MB rodam em duas passadas no `libx264` para garantir a verificação final em bytes.
- **AV1 AMF com FPS da fonte em vários trechos.** Bloqueado quando o grafo de filtros junta múltiplas entradas de vídeo, porque o filtro remove o FPS nominal; basta escolher um FPS explícito ou outro encoder.
- **Passo para trás e solta imediata em GOP longo.** Sem proxy, o retrocesso quadro a quadro e a solta em movimento em arquivos 1440p60 de GOP longo dependem da decodificação desde o keyframe anterior; com proxy, ambos ficam abaixo de 100 ms p95.
- **Ainda não verificado:** benchmarks em NVIDIA NVENC e Intel QSV, pipeline HDR / 10 bits e monitores mistos com DPI diferente.

## Decisões principais

- **Go + Dear ImGui sobre um único device D3D11.** O preview (`libmpv` D3D11 render API), as miniaturas, as formas de onda e a interface dividem o mesmo device D3D11 e desenham no mesmo quadro — sem HWND filho e sem cópia de pixels pela RAM.
- **Loader nativo de fontes em DirectWrite.** Ligado diretamente ao atlas dinâmico do Dear ImGui 1.93 (`ImFontLoader`) usando a própria `dwrite.dll` do Windows: *hinting* alinhado à grade e escala exata pelo *em-square* CSS, sem embutir FreeType.
- **Swap chain flip-model com latência 1 e waitable object.** Zera os descartes de VO de 19 para 0 em 1.000 ciclos de play/retomada e derruba a latência de play de 81,6 para 41,2 ms p95 (PresentMon a 320 Hz).
- **Loop orientado a eventos.** Dorme com espera infinita quando nada muda (0% CPU, 0 acordadas periódicas) e para de desenhar quando a janela está minimizada ou ocluída pelo DWM.
- **Atlas único escalonado de miniaturas e waveforms em lote.** As miniaturas dividem uma única textura D3D11 que começa em 32 células (1,76 MiB) e cresce sob demanda até 128 via `CopySubresourceRegion`, economizando ~5 MiB de VRAM no playback. Todas as barras Peak + RMS visíveis vão em uma única chamada cgo por quadro.
- **Proxies HEVC sob demanda em vez de decodificação reversa.** O modo reverso estourava timeout e caía para software; o proxy HEVC AMF GOP 15 entrega retrocesso em 47,5 ms p95 ocupando ~1,86 GiB/h, sem derrubar quadros do preview durante a geração.
- **Refinamento pré-solta no arraste com preempção.** Parar o ponteiro na régua por 100 ms antecipa o seek exato (levando a solta após mirar em 1440p60 de 350,6 para 4,1 ms p95 sem proxy); voltar a arrastar cancela o seek em voo na hora.
- **FFmpeg / ffprobe como subprocessos gerenciados.** Argumentos estruturados, cancelamento, limpeza por Job Object do Windows, caches com teto em bytes e publicação atômica via arquivo temporário.

## Desempenho em resumo

Medido em um Ryzen 7 5800XT com Radeon RX 7600 (Windows 11, build otimizado):

| | Resultado |
| --- | --- |
| Abertura até janela interativa | 110,6 ms p95 (vazia), 112,9 ms p95 (com vídeo) |
| Em repouso (vazia, pausada, minimizada ou ocluída) | 0% CPU, 0 acordadas periódicas |
| Cadência em playback 1440p60 | 60,00 fps, 0 descartes; UI + submissão D3D11 em 465 µs p95 |
| Play / pausa até o quadro exibido (PresentMon 320 Hz) | 41,2 ms / 43,4 ms p95 |
| Passo para frente | 47,9 ms p95 (1440p60), 47,7 ms p95 (OBS 1080p60) |
| Passo para trás (com proxy Equilibrado) | 47,5 ms p95 (29,8 ms p95 com proxy Responsivo) |
| Solta na régua após mirar, sem proxy (250 / 450 ms) | 212,4 / 4,1 ms p95 (1440p60), 94,1 / 4,2 ms p95 (OBS) |
| Memória em playback 1440p60 | 371,7 MiB private commit, 244,8 MiB VRAM dedicada |
| 10 ciclos de abrir → tocar → exportar → fechar | handles estáveis a partir do ciclo 8 (sem vazamento) |

Todas as tabelas, comparações A/B e matrizes de qualidade de exportação estão na [**página de benchmarks**](docs/benchmarks-pt-BR.md).

## Como compilar

Requer Windows 11 x64, Go 1.27.3, w64devkit 2.10.1 (GCC 16.2.0) e cópias locais dos arquivos fixados do `cimgui-go`, headers do `libmpv` e `libmpv-2.dll` (versões e hashes em `scripts/native-inputs.json`, `scripts/mpv-inputs.json` e `internal/playback/runtime.json`).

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

Para rodar as verificações, execute `.\scripts\check.ps1 @tools` (use `-Quick` para formatação, vet e testes unitários sem fixtures de mídia).

## Licença e avisos de terceiros

O iridium é licenciado sob a [GNU General Public License v3.0](LICENSE).

- **Preview e processamento de mídia:** `libmpv` (headers `client.h`/`render.h`/`render_d3d11.h` em ISC, runtime em GPLv2+/GPLv3) e `FFmpeg` / `ffprobe` (LGPLv2.1+ / GPLv3 quando compilado com `libx264`/`libx265`). Os binários não ficam versionados neste repositório; veja [`third_party/licenses/`](third_party/licenses/).
- **Interface e recursos embutidos:** [Dear ImGui](https://github.com/ocornut/imgui) (MIT), [cimgui-go](https://github.com/AllenDang/cimgui-go) (MIT), [DM Sans](https://fonts.google.com/specimen/DM+Sans) e [DM Mono](https://fonts.google.com/specimen/DM+Mono) (SIL OFL 1.1) e ícones [Lucide](https://lucide.dev/) (ISC). Os textos completos ficam em [`third_party/licenses/`](third_party/licenses/).
