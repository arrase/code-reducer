---
hide:
  - toc
---

<div class="hero-section">
  <div class="hero-eyebrow">
    <i class="fa-solid fa-file-code" aria-hidden="true"></i>
    <span>Static-Grounded Local LLM Wiki Generator</span>
  </div>
  <h1>Code Reducer</h1>
  <p class="hero-subtitle">
    A lightweight Go CLI that generates, verifies, and queries grounded architecture and module documentation wikis for codebases using local LLMs via Ollama.
  </p>
  <div class="hero-badges">
    <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat&logo=go" alt="Go Version"></a>
    <a href="https://ollama.com/"><img src="https://img.shields.io/badge/Ollama-Local_Inference-black?style=flat&logo=ollama" alt="Ollama Support"></a>
    <a href="#"><img src="https://img.shields.io/badge/LLM-100%25_Private-purple?style=flat" alt="100% Private"></a>
    <a href="https://opensource.org/licenses/MIT"><img src="https://img.shields.io/badge/License-MIT-yellow.svg" alt="License: MIT"></a>
  </div>
  <div class="hero-badges">
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=alert_status" alt="Quality Gate Status"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=coverage" alt="Coverage"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=bugs" alt="Bugs"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=vulnerabilities" alt="Vulnerabilities"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=code_smells" alt="Code Smells"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=sqale_index" alt="Technical Debt"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=duplicated_lines_density" alt="Duplicated Lines (%)"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=security_rating" alt="Security Rating"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=reliability_rating" alt="Reliability Rating"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=sqale_rating" alt="Maintainability Rating"></a>
    <a href="https://sonarcloud.io/summary/overall?id=arrase_code-reducer"><img src="https://sonarcloud.io/api/project_badges/measure?project=arrase_code-reducer&amp;metric=ncloc" alt="Lines of Code"></a>
  </div>
</div>

<div class="section-header">
  <h2>Key Features</h2>
  <span>Static analysis, KV-cache efficiency &amp; Merkle caching</span>
</div>

<div class="projects-grid">
  <div class="feature-card">
    <i class="fa-solid fa-sitemap feature-icon" aria-hidden="true"></i>
    <h3>Static-Grounded 5-Stage Pipeline</h3>
    <p>Extracts AST symbols, imports, manifests, and dependency graphs offline, then runs fast-path topological module synthesis without context bloat.</p>
  </div>
  <div class="feature-card">
    <i class="fa-solid fa-user-shield feature-icon" aria-hidden="true"></i>
    <h3>Ollama Auto-Discovery &amp; KV Reuse</h3>
    <p>Introspects <code>/api/show</code> for capabilities, context limits, thinking levels, and sampling params while keeping prompts prefix-stable for KV/SSM cache hits.</p>
  </div>
  <div class="feature-card">
    <i class="fa-solid fa-bolt feature-icon" aria-hidden="true"></i>
    <h3>Content-Addressed Merkle Cache</h3>
    <p>Stores per-artifact JSON blobs under <code>.code-reducer/cache/</code> with stage-scoped SHA-256 keys for instant no-op reruns, resume on interrupt, and branch switching.</p>
  </div>
  <div class="feature-card">
    <i class="fa-solid fa-sliders feature-icon" aria-hidden="true"></i>
    <h3>Minimal Config &amp; Multilingual Output</h3>
    <p>Clean <code>.code-reducer.yaml</code> with 4-tier precedence (CLI &gt; Env &gt; YAML &gt; Defaults), optional prompt overrides, and target language selection (<code>--language</code>).</p>
  </div>
  <div class="feature-card">
    <i class="fa-solid fa-lock feature-icon" aria-hidden="true"></i>
    <h3>Enterprise Security Sandbox</h3>
    <p>Symlink-safe path containment (<code>SafeResolve</code>), atomic <code>O_EXCL</code> process locking (<code>.code-reducer/lock</code>), and atomic temp-file writes.</p>
  </div>
  <div class="feature-card">
    <i class="fa-solid fa-magnifying-glass feature-icon" aria-hidden="true"></i>
    <h3>BM25 Search &amp; Deterministic Wiki</h3>
    <p>Built-in <code>search</code> and <code>read</code> commands with provenance headers and path boosting, plus deterministic Public API tables, Mermaid sanitization, and link checks.</p>
  </div>
</div>

<div class="section-header">
  <h2>Resource Efficiency &amp; Local GPU Execution</h2>
  <span>Fixed context budgeting &amp; zero model reloads</span>
</div>

Designed for local workstations, **Code-Reducer** runs strictly sequentially (`concurrency = 1`) with a fixed `num_ctx`, `keep_alive: 10m`, and thinking-aware context reserves so Ollama keeps the model warm without VRAM multiplication or reload churn.

![VRAM Usage](screenshots/vram_usage.png)

<div class="section-header">
  <h2>Documentation</h2>
  <span>Architecture, caching &amp; CLI reference</span>
</div>

Explore the guides below to learn more about Code-Reducer's design, configuration, and workflows:

<div class="projects-grid">
  <a href="architecture/" class="feature-card">
    <div class="card-top">
      <i class="fa-solid fa-cubes feature-icon" aria-hidden="true"></i>
      <span class="card-badge">Read →</span>
    </div>
    <h3>Architecture &amp; Pipeline</h3>
    <p>Deep dive into offline static analysis, thinking-aware token budgeting, topological module synthesis, deterministic finalization, and BM25 search.</p>
  </a>
  <a href="map-reduce-caching/" class="feature-card">
    <div class="card-top">
      <i class="fa-solid fa-database feature-icon" aria-hidden="true"></i>
      <span class="card-badge">Read →</span>
    </div>
    <h3>Merkle Cache &amp; KV-Cache</h3>
    <p>Learn how stage-scoped SHA-256 Merkle keys, atomic persistence, phase batching, and shared prefixes minimize LLM calls and prompt eval time.</p>
  </a>
  <a href="security-concurrency/" class="feature-card">
    <div class="card-top">
      <i class="fa-solid fa-shield-halved feature-icon" aria-hidden="true"></i>
      <span class="card-badge">Read →</span>
    </div>
    <h3>Security Sandbox &amp; Concurrency</h3>
    <p>Understand <code>SafeResolve</code> traversal guards, atomic locking in <code>.code-reducer/lock</code>, and TOCTOU-safe atomic file writes.</p>
  </a>
  <a href="configuration/" class="feature-card">
    <div class="card-top">
      <i class="fa-solid fa-gears feature-icon" aria-hidden="true"></i>
      <span class="card-badge">Read →</span>
    </div>
    <h3>Configuration &amp; Prompts</h3>
    <p>Reference for minimal <code>.code-reducer.yaml</code>, 4-tier resolution, Ollama sampling auto-discovery, thinking effort, and optional prompt overrides.</p>
  </a>
  <a href="cli-wizard/" class="feature-card">
    <div class="card-top">
      <i class="fa-solid fa-terminal feature-icon" aria-hidden="true"></i>
      <span class="card-badge">Read →</span>
    </div>
    <h3>CLI Commands &amp; Setup Wizard</h3>
    <p>Guide to <code>setup</code>, <code>generate</code>, <code>search</code>, <code>read</code>, and <code>cache</code> subcommands, persistent flags, and interactive setup.</p>
  </a>
  <a href="performance-vram/" class="feature-card">
    <div class="card-top">
      <i class="fa-solid fa-microchip feature-icon" aria-hidden="true"></i>
      <span class="card-badge">Read →</span>
    </div>
    <h3>Performance &amp; VRAM Usage</h3>
    <p>Token budgeting, thinking-reserve math, KV/SSM cache efficiency, and local GPU configuration guidance.</p>
  </a>
  <a href="installation/" class="feature-card">
    <div class="card-top">
      <i class="fa-solid fa-download feature-icon" aria-hidden="true"></i>
      <span class="card-badge">Read →</span>
    </div>
    <h3>Installation &amp; Building</h3>
    <p>Step-by-step instructions for building Code-Reducer from source using Go 1.26+, downloading releases, and running your first wiki generation.</p>
  </a>
</div>
