export const GITHUB_URL = "https://github.com/Yashh56/atlas";
export const INSTALL_COMMAND = "curl -fsSL https://atlas.yashh56.dev/install.sh | sh";

export const MONO_STYLE = { fontFamily: "'IBM Plex Mono', ui-monospace, monospace" } as const;

export const TERMINAL_STAGES = [
  { num: "01", label: "Analyze project", result: "Next.js · pnpm", tone: "muted" },
  { num: "02", label: "Build locally", result: "Failed", tone: "error" },
  { num: "03", label: "Diagnose & repair", result: "Patch applied", tone: "success" },
  { num: "04", label: "Deploy to cloud", result: "Vercel", tone: "muted" },
  { num: "05", label: "Verify deployment", result: "Healthy", tone: "success" },
] as const;

export const PRODUCT_FACTS = [
  { category: "RUNTIME", fact: "Written in Go" },
  { category: "BUILD", fact: "Runs locally" },
  { category: "REPAIR", fact: "Bounded AI fixes" },
  { category: "TARGET", fact: "Your cloud provider" },
] as const;

export const PIPELINE_STAGES = [
  {
    num: "01",
    marker: "→",
    title: "Analyze & audit",
    description: "Detect the framework and workspace, then check for required environment variables.",
    highlighted: false,
  },
  {
    num: "02",
    marker: "→",
    title: "Build locally",
    description: "Run the framework build in an isolated workspace and capture compiler output.",
    highlighted: false,
  },
  {
    num: "03",
    marker: "→",
    title: "Repair if needed",
    description: "Diagnose failures with your configured model and apply exact-match patches.",
    highlighted: true,
  },
  {
    num: "04",
    marker: "→",
    title: "Deploy",
    description: "Ship the successful build to your chosen cloud provider.",
    highlighted: false,
  },
  {
    num: "05",
    marker: "✓",
    title: "Verify & roll back",
    description: "Check the live deployment and revert if verification fails.",
    highlighted: false,
  },
] as const;

export const GUARDRAILS = [
  {
    icon: "/landing/guardrail-sandbox.svg",
    title: "Sandboxed, reversible fixes",
    description: "Exact-match patches run in isolation. Snapshots let Atlas revert a failed fix.",
  },
  {
    icon: "/landing/guardrail-secrets.svg",
    title: "Secrets stay out of model context",
    description:
      "Atlas checks for required credentials and keeps secret values in the OS keychain, out of prompts and logs.",
  },
  {
    icon: "/landing/guardrail-retry.svg",
    title: "Retry limits and deployment rollback",
    description:
      "Repairs stop at a hard retry limit. When live health checks fail, Atlas can restore the last verified deployment.",
  },
] as const;

export const STACK_CATEGORIES = [
  {
    icon: "/landing/category-web.svg",
    title: "Web frameworks",
    items: ["Next.js", "React", "Vite", "Astro", "SvelteKit", "Nuxt", "Remix"],
  },
  {
    icon: "/landing/category-backend.svg",
    title: "Backends & languages",
    items: ["Go", "Node.js", "Express", "Django", "Python", "Cargo / Rust"],
  },
  {
    icon: "/landing/category-cloud.svg",
    title: "Cloud providers",
    items: ["Render", "Vercel", "Netlify", "Railway"],
  },
] as const;

export const CODING_AGENTS = [
  { name: "Claude Code", iconClass: "devicon-claudecode-original colored" },
  { name: "Codex", iconClass: "devicon-codex-plain colored" },
  { name: "Antigravity", iconClass: "devicon-antigravity-plain colored" },
] as const;

export const FAQ_ITEMS = [
  {
    question: "When does Atlas use AI?",
    answer:
      "Only when the local build fails. Atlas sends diagnostics to your configured model to propose a patch, then checks the fix within a limited number of retries.",
  },
  {
    question: "Which model providers can Atlas use?",
    answer:
      "Atlas supports Anthropic, OpenAI, Google Gemini, Mistral, Groq, xAI (grok), local offline models via Ollama (local), zero-API-key coding-agent CLIs (--agent claude, codex, or agy), and deployments without an LLM API key (--model none).",
  },
  {
    question: "How does Atlas handle monorepos?",
    answer:
      "Atlas discovers pnpm, Turborepo, Nx, Lerna, and npm/yarn/bun workspaces automatically. Target any package with --workspace <name> or --dir <path> while inheriting root lockfiles.",
  },
  {
    question: "How does Atlas keep credentials private?",
    answer:
      "Secret values live in your OS keychain or environment variables and are never printed to terminal output, written to session files, or sent in model prompts.",
  },
  {
    question: "Can Atlas provision PostgreSQL on Render?",
    answer:
      "Yes. For Django projects deployed to Render, Atlas provisions a managed PostgreSQL instance and wires DATABASE_URL directly into your service environment.",
  },
] as const;
