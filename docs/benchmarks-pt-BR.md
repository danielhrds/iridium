# iridium: benchmarks e medições

**Ler em:** [English](benchmarks.md) · Português (Brasil) · [Voltar ao README](../README-pt-BR.md)

Medido em um Ryzen 7 5800XT (16 threads) com Radeon RX 7600, Windows 11, monitor principal de 320 Hz e secundário de 144 Hz, em builds otimizados. Salvo indicação, os testes usam dois arquivos a 60 fps: um H.264/AAC sintético de 2560×1440 (GOP de 2,0 s) e uma gravação OBS AV1/AAC de 1920×1082 (GOP de 4,17 s), ambos decodificados via D3D11VA. Comparações rodam em pares alternados na mesma máquina e modo de build.

## Abertura e repouso

| Cenário | p50 | p95 | p99 | Observação |
| --- | ---: | ---: | ---: | --- |
| Abertura até janela interativa (vazia) | 108,1 ms | 110,6 ms | 112,9 ms | 20 execuções |
| Abertura até janela interativa (vídeo 1080p60) | 108,3 ms | 112,9 ms | 114,6 ms | primeiro quadro de vídeo em 460,7 ms p95 |
| Abrir vídeo com a janela já aberta | 371,6 ms | 383,3 ms | 386,6 ms | 20 execuções |
| Idle: vazia, pausada, minimizada ou ocluída (6 s) | 0% CPU | 0% CPU | 0% CPU | 0 quadros, 0 Presents, 0 acordadas periódicas |
| Reexibir janela ocluída até o 1º Present | — | — | — | 2,07–2,54 ms |
| Campo de texto em foco, parado (acordadas/s) | 16,0 → **1,5** | 16,0 → **1,5** | 16,0 → **1,5** | primeira tecla até Present em 0,59 ms p50 |

Em repouso, o loop de eventos dorme com espera infinita (`INFINITE`). Quando a janela está minimizada ou ocluída pelo DWM, o desenho para por completo.

## Reprodução e apresentação

Reprodução 1440p60 em janela 1920×1080 (3 execuções de 5 s, 901 quadros):

| Etapa | p50 | p95 | p99 |
| --- | ---: | ---: | ---: |
| UI (widgets, overlay de recorte, ImGui) | 267 µs | 414 µs | 524 µs |
| Submissão D3D11 | 40 µs | 67 µs | 196 µs |
| **UI + submissão D3D11** | **311 µs** | **465 µs** | **594 µs** |
| Chamada de Present | 210 µs | 321 µs | 410 µs |
| Intervalo entre Presents | 16,66 ms | 17,92 ms | 18,63 ms |

Zero descartes de VO e zero do decoder a 60,00 fps. Arrastar o recorte ao vivo durante a reprodução 1440p60 manteve 60,00 fps com 0 descartes e 316 µs p95 de UI + submissão.

### Swap chain waitable (latência de quadro 1)

Swap chain padrão contra flip-model waitable com latência máxima 1, em pares alternados em 1440p60:

| Teste | Antes | Depois |
| --- | ---: | ---: |
| 1.000 ciclos de play/retomada, descartes VO | 19 | **0** |
| 1.000 ciclos de play/retomada, confirmação de play (p50 / p95) | 13,4 / 69,6 ms | **8,5 / 11,4 ms** |
| 36 ciclos de replay com fila cheia, descartes VO | 30 | **0** |

Do pedido até o quadro exibido na tela, medido com PresentMon (ETW) no monitor de 320 Hz (3 pares alternados, 24 ações cada):

| Ação | Padrão (p50 / p95) | Waitable (p50 / p95) | Correlacionadas |
| --- | ---: | ---: | ---: |
| Play | 37,0 / 81,6 ms | **21,9 / 41,2 ms** | 24/24 → 24/24 |
| Pausa | 26,5 / 43,0 ms | 30,0 / 43,4 ms | 22/24 → 24/24 |
| Seek exato (1440p60, sem proxy) | 213,4 / 216,2 ms | **183,4 / 202,1 ms** | 8/24 → 24/24 |

## Passo de quadro e arraste na régua

### Passo quadro a quadro com as setas (pedido até Present)

| Direção e mídia | Antes (p50 / p95) | Depois (p50 / p95) |
| --- | ---: | ---: |
| Avanço, H.264 1440p60 | 56,7 / 81,9 ms | **22,9 / 47,9 ms** |
| Avanço, OBS AV1 1080p60 | 56,8 / 83,7 ms | **25,5 / 47,7 ms** |
| Retrocesso, H.264 1440p60 (original) | — | 195,5 / 414,1 ms |
| Retrocesso, OBS AV1 1080p60 (original) | — | 163,1 / 336,7 ms |
| Retrocesso, OBS com proxy Equilibrado (GOP 15) | — | **37,1 / 47,5 ms** |
| Retrocesso, OBS com proxy Responsivo (GOP 8) | — | **29,8 ms p95** |

O avanço caiu abaixo de 50 ms p95 ao retirar a espera programada do mpv quando o vídeo está pausado. O retrocesso em originais de GOP longo é limitado pela decodificação desde o keyframe anterior; um proxy HEVC sob demanda traz o tempo para menos de 50 ms p95.

### Arraste contínuo na régua

Arraste do mouse a 60 Hz em mira lenta (~2,5 s/s) e varredura rápida (~20 s/s), 3 pares alternados por fonte (9 passadas por linha):

| Fonte e modo | Velocidade | Quadros distintos | Atraso visual (p50 / p95) | Solta imediata (p50 / p95) | Intervalo UI p95 | Descartes |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| H.264 1440p60 · Original | Lento | 23 | 374,5 / 771,6 ms | 337,8 / 350,5 ms | 7,8 ms | 0 |
| H.264 1440p60 · Proxy (GOP 15) | Lento | **211** | **69,3 / 127,9 ms** | **66,6 / 78,6 ms** | 9,4 ms | 0 |
| H.264 1440p60 · Original | Rápido | 150 | 56,4 / 112,6 ms | 338,3 / 352,0 ms | 7,9 ms | 0 |
| H.264 1440p60 · Proxy (GOP 15) | Rápido | **803** | **22,1 / 36,6 ms** | **56,2 / 77,5 ms** | 9,4 ms | 0 |
| OBS AV1 1080p60 · Original | Lento | 21 | 585,3 / 1.424,0 ms | 100,2 / 146,2 ms | 7,2 ms | 0 |
| OBS AV1 1080p60 · Proxy (GOP 15) | Lento | **208** | **72,5 / 128,4 ms** | **18,0 / 25,1 ms** | 7,0 ms | 0 |
| OBS AV1 1080p60 · Original | Rápido | 90 | 101,8 / 210,3 ms | 154,3 / 185,2 ms | 7,3 ms | 0 |
| OBS AV1 1080p60 · Proxy (GOP 15) | Rápido | **782** | **21,8 / 35,0 ms** | **16,8 / 21,6 ms** | 6,8 ms | 0 |

### Refinamento pré-solta e preempção ao retomar o arraste

Quando o ponteiro para na régua por 100 ms, um timer de disparo único antecipa o seek exato (sem proxy, alvos no meio do GOP, 3 pares alternados):

| Fonte (original) | Pausa antes de soltar | Controle (p50 / p95) | Com refinamento (p50 / p95) | Pronto antes de soltar |
| --- | --- | ---: | ---: | ---: |
| H.264 1440p60 | 0 ms (em movimento) | 291,0 / 373,7 ms | 296,8 / 340,4 ms | 0/9 → 0/9 |
| H.264 1440p60 | 250 ms (mira curta) | 278,5 / 325,1 ms | **137,4 / 212,4 ms** | 0/9 → 0/9 |
| H.264 1440p60 | 450 ms (mira parada) | 323,5 / 350,6 ms | **1,1 / 4,1 ms** | 0/9 → **9/9** |
| OBS AV1 1080p60 | 0 ms (em movimento) | 164,3 / 243,4 ms | 162,3 / 237,4 ms | 0/9 → 0/9 |
| OBS AV1 1080p60 | 250 ms (mira curta) | 159,6 / 237,4 ms | **3,2 / 94,1 ms** | 0/9 → **6/9** |
| OBS AV1 1080p60 | 450 ms (mira parada) | 164,0 / 235,1 ms | **1,6 / 4,2 ms** | 0/9 → **9/9** |

Se o usuário voltar a arrastar enquanto o seek de refinamento está em andamento, o novo seek aproximado o interrompe imediatamente:

| Fonte (original) | 1º quadro novo (p50 / p95) | Atraso visual na retomada (p50 / p95) | Descartes |
| --- | ---: | ---: | ---: |
| H.264 1440p60 · sem preempção | 306,3 / 687,3 ms | 81,1 / 331,8 ms | 0 |
| **H.264 1440p60 · com preempção** | **179,9 / 262,5 ms** | **59,8 / 137,5 ms** | **0** |
| OBS AV1 1080p60 · sem preempção | 153,7 / 221,9 ms | 139,1 / 236,5 ms | 0 |
| **OBS AV1 1080p60 · com preempção** | **92,6 / 167,5 ms** | **115,7 / 213,5 ms** | **0** |

## Memória e VRAM

| Cenário | Private commit | VRAM dedicada | Observação |
| --- | ---: | ---: | --- |
| Janela vazia | 83,1 MiB | 11,6 MiB | — |
| Reprodução 1440p60 (interface atual) | **371,7 MiB** | **244,8 MiB** | D3D11VA, 0 descartes |
| Reprodução 1440p60 sustentada (15 min) | 376,9 MiB p95 | 250,0 MiB p95 | 0,000 MiB/min após estabilizar |
| Reprodução OBS AV1 1080p60 | 285,5 MiB p95 | 145,6 MiB p95 | D3D11VA |
| Atlas dinâmico de fontes (DirectWrite) | — | 256 KiB | 5 fontes, 1 textura (512×128), sem rebuild em escala/DPI |
| 10 ciclos (abrir → tocar → exportar → fechar) | 267 → 279 MiB | — | handles estáveis desde o ciclo 8 (1.419), 8 goroutines |

Impacto individual de cada otimização de memória, medido A/B:

| Mudança | Antes | Depois |
| --- | ---: | ---: |
| DXGI `Trim()` ao fechar o player (pico na reabertura 1440p60) | 645,8 MiB | **494,6 MiB** |
| Forçar interop D3D11VA sem D3D9 (1440p60 p95 / pico de reabertura) | 406,5 / 491,8 MiB | **375,7 / 459,8 MiB** |
| Forçar interop D3D11VA (OBS 1080p60 p95 / pico de reabertura) | 316,9 / 340,7 MiB | **285,5 / 309,4 MiB** |
| Atlas escalonado de miniaturas, 32 → 64 → 128 células (VRAM / commit) | 249,8 / 375,4 MiB | **244,8 / 371,7 MiB** |

### Sincronismo do áudio importado

Reprodução contínua de 5 minutos com faixa de áudio importada separada, medida via captura WASAPI por processo (14/14 execuções aprovadas):

| Medida | Resultado |
| --- | --- |
| Desvio inicial | 5,28 ms |
| Pior \|deriva\| (p95 / pico) | **5,29 / 6,00 ms** |
| Re-seeks corretivos | **0** |

## Proxies de preview

OBS AV1/AAC 1920×1082 a 60 fps (58,6 s, 3.518 quadros) convertido para HEVC AMF GOP 15, QP 32, na resolução original:

| Medida | Resultado |
| --- | --- |
| Tamanho do proxy | 31,1 MiB (33,4 MB/min, 1,86 GiB/h) |
| VMAF médio contra o original | 92,58 |
| Geração + validação por pacotes (antes → depois) | 29,54 s → **14,20 s** p50 (−51,9%) |
| Troca original → proxy no playhead | 125,7 ms p50 |
| Reprodução ao vivo durante a geração em segundo plano | 60 fps, 0 descartes, VRAM (162,7 MiB) e commit (287,2 MiB) inalterados |

## Qualidade e velocidade de exportação

### Tamanho alvo (preset de 50 MB)

Clipes completos exportados na resolução da fonte a 60 fps, AAC 160 kb/s, calibrados para 48,5–50,0 MB decimais. Cada célula traz `tamanho (MB) / VMAF médio / VMAF p05 / PSNR-Y (dB)`:

| Encoder | H.264 1440p60 (45 s) | OBS AV1 1080p60 (58,6 s) |
| --- | ---: | ---: |
| `libx264` medium (preset de 50 MB do app) | 49,41 / 90,41 / 87,83 / 38,59 | 49,47 / 96,70 / 93,94 / 45,51 |
| H.264 AMF balanced | 49,20 / 88,46 / 85,97 / 38,22 | 49,13 / 93,84 / 87,30 / 44,31 |
| H.264 AMF quality | 49,29 / 88,97 / 86,81 / 38,42 | 49,18 / 94,28 / 88,19 / 44,64 |
| HEVC AMF balanced | 49,47 / 90,12 / 88,04 / 38,89 | 49,25 / 96,60 / 93,12 / 46,75 |
| HEVC AMF quality | 49,28 / 90,24 / 88,16 / 38,93 | 49,22 / 96,69 / 93,15 / 46,88 |
| AV1 AMF balanced | 48,96 / 91,21 / 89,38 / 39,16 | 49,24 / 97,24 / 94,39 / 48,12 |
| **AV1 AMF quality** | **49,11 / 91,79 / 90,28 / 39,60** | **49,22 / 97,70 / 95,08 / 49,59** |

### Mesmo bitrate (6 Mb/s de vídeo)

Cada célula traz `Mb/s efetivos / VMAF médio / VMAF p05 / PSNR-Y (dB)`:

| Encoder | H.264 1440p60 | OBS AV1 1080p60 |
| --- | ---: | ---: |
| `libx264` medium | 6,00 / 87,57 / 84,23 / 37,07 | 6,01 / 95,41 / 91,67 / 45,20 |
| H.264 AMF balanced | 5,94 / 83,79 / 80,32 / 36,58 | 5,94 / 92,90 / 85,21 / 43,72 |
| H.264 AMF quality + 2 B-frames | 6,03 / 86,76 / 83,74 / 37,44 | 5,99 / 93,68 / 84,91 / 44,41 |
| HEVC AMF quality + pré-análise | 6,00 / 87,57 / 85,14 / 37,73 | 6,00 / 96,24 / 92,25 / 46,37 |
| **AV1 AMF quality** | **5,97 / 89,90 / 88,10 / 38,41** | **5,99 / 97,37 / 94,68 / 48,82** |

### Exportação com reprodução simultânea

Trecho de 15 s exportado na resolução original, 60 fps e 6 Mb/s enquanto o clipe inteiro toca no preview (3 execuções alternadas por linha; CPU é o total nos 16 threads lógicos):

| Fonte | Encoder | Tempo (p50) | CPU (p50) | VRAM preview | VRAM combinada | Descartes no preview |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 1440p60 | H.264 AMF balanced | 8,12 s | 9,7% | 232,6 MiB | 280,1 MiB | 0 |
| 1440p60 | AV1 AMF balanced | 8,27 s | 10,8% | 233,1 MiB | 281,6 MiB | 0 |
| 1440p60 | AV1 AMF quality | 20,12 s | 4,2% | 233,1 MiB | 281,6 MiB | 0 |
| 1440p60 | HEVC AMF + pré-análise (descartado) | 10,88 s | 8,8% | 233,1 MiB | 680,7 MiB | 1 |
| 1440p60 | `libx264` medium | 21,40 s | 20,8% | 233,1 MiB | 233,1 MiB | 0 |
| OBS 1080p60 | H.264 AMF balanced | 5,63 s | 10,5% | 147,7 MiB | 180,0 MiB | 0 |
| OBS 1080p60 | AV1 AMF balanced | 6,17 s | 12,0% | 147,7 MiB | 181,0 MiB | 0 |
| OBS 1080p60 | AV1 AMF quality | 11,83 s | 6,5% | 147,7 MiB | 177,7 MiB | 0 |
| OBS 1080p60 | HEVC AMF + pré-análise (descartado) | 7,35 s | 11,3% | 147,7 MiB | 507,6 MiB | 4 |
| OBS 1080p60 | `libx264` medium | 18,65 s | 20,4% | 147,7 MiB | 147,7 MiB | 0 |

A pré-análise no HEVC foi descartada por elevar a VRAM combinada para 508–681 MiB e causar 5 descartes no preview ao longo das rodadas. Os dois presets de AV1 AMF mantiveram 0 descartes.

### Custo do diagnóstico opt-in

| Coleta (painel fechado, 1440p60) | Intervalo entre Presents (p50 / p95) | Registro (p95) | Alocações no microbenchmark | CPU em idle |
| --- | ---: | ---: | ---: | ---: |
| Desligada | 16,66 / 17,86 ms | 0 µs | 0,73 ns/op, 0 B | 0% |
| Ligada | 16,66 / 17,86 ms | 1 µs | 55,66 ns/op, 0 B | 0% |
