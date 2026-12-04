import { useEffect, useState, type MouseEvent } from "react";
import { GITHUB_URL, MONO_STYLE, PRODUCT_FACTS, TERMINAL_STAGES } from "./landingData";

interface HeroProps {
  onNavigateSection: (e: MouseEvent<HTMLAnchorElement>, sectionId: string) => void;
}

interface ReleaseInfo {
  tag: string;
  label: string;
  url: string;
}

const DEFAULT_RELEASE: ReleaseInfo = {
  tag: "v0.4.0",
  label: "MONOREPOS & SECRET AUDITING",
  url: `${GITHUB_URL}/releases`,
};

function formatReleaseSubtitle(name: string | undefined, tag: string): string {
  if (!name) return "LATEST RELEASE";
  const parts = name.split(/\s+[—–-]\s+/);
  const raw = parts.length > 1 ? parts.slice(1).join(" — ") : name.replace(tag, "").trim();
  const cleaned = raw.trim().toUpperCase();
  return cleaned || "LATEST RELEASE";
}

export function Hero({ onNavigateSection }: HeroProps) {
  const [release, setRelease] = useState<ReleaseInfo>(DEFAULT_RELEASE);

  useEffect(() => {
    const controller = new AbortController();

    fetch("https://api.github.com/repos/Yashh56/atlas/releases/latest", {
      signal: controller.signal,
      headers: { Accept: "application/vnd.github+json" },
    })
      .then((res) => (res.ok ? res.json() : null))
      .then((data) => {
        if (!data || typeof data.tag_name !== "string") return;
        setRelease({
          tag: data.tag_name,
          label: formatReleaseSubtitle(data.name, data.tag_name),
          url: typeof data.html_url === "string" ? data.html_url : DEFAULT_RELEASE.url,
        });
      })
      .catch(() => {
        // Keep fallback release badge on network error or abort
      });

    return () => controller.abort();
  }, []);

  return (
    <section className="w-full flex flex-col items-center gap-[64px] pt-[56px] md:pt-[80px] px-6 md:px-[48px]">
      <div className="w-full max-w-[1200px] flex flex-col lg:flex-row items-center gap-[48px]">
        <div className="flex-1 flex flex-col items-start gap-[24px] w-full max-w-[550px]">
          <a
            href={release.url}
            target="_blank"
            rel="noreferrer"
            className="bg-[#e8eddf] dark:bg-[#1a3026] hover:bg-[#dfe6d4] dark:hover:bg-[#213a2c] transition-colors rounded-[4px] px-[10px] py-[7px] flex items-center gap-[9px]"
          >
            <img src="/landing/release-indicator.svg" alt="" width={6} height={6} className="block shrink-0" />
            <span
              className="text-[11px] leading-[15px] tracking-[0.1px] text-[#18382a] dark:text-[#c9f58e] whitespace-pre"
              style={MONO_STYLE}
            >
              {`${release.tag}  /  ${release.label}`}
            </span>
          </a>

          <h1 className="font-semibold text-[52px] sm:text-[64px] lg:text-[76px] leading-[1.05] lg:leading-[80px] tracking-[-2.5px] lg:tracking-[-3.8px] text-[#182720] dark:text-[#f4f8f1]">
            <span className="block">Deploy from</span>
            <span className="block">your terminal.</span>
          </h1>

          <p className="text-[18px] lg:text-[19px] leading-[28px] lg:leading-[30px] text-[#48594e] dark:text-[#aabeb0]">
            Atlas is a self-healing deployment CLI written in Go. It builds locally, diagnoses failures, and ships to
            your cloud.
          </p>

          <div className="flex flex-wrap items-start gap-[10px]">
            <a
              href="#quickstart"
              onClick={(e) => onNavigateSection(e, "quickstart")}
              className="bg-[#18382a] dark:bg-[#c9f58e] rounded-[7px] px-[16px] py-[13px] flex items-center gap-[10px] hover:bg-[#12251d] dark:hover:bg-[#b8e878] transition-colors"
            >
              <span className="font-semibold text-[14px] leading-[20px] text-[#f4f8f1] dark:text-[#12251d]">
                Get started
              </span>
              <span className="font-medium text-[15px] leading-[20px] text-[#c9f58e] dark:text-[#18382a]">↓</span>
            </a>
            <a
              href="/docs"
              className="border border-[#cdd5c8] dark:border-[#344b3e] rounded-[7px] px-[16px] py-[12px] flex items-center gap-[10px] hover:bg-[#f3f4ec] dark:hover:bg-[#1a3026] transition-colors"
            >
              <span className="font-semibold text-[14px] leading-[20px] text-[#182720] dark:text-[#f4f8f1]">
                Read the docs
              </span>
              <span className="font-medium text-[15px] leading-[20px] text-[#18382a] dark:text-[#c9f58e]">→</span>
            </a>
          </div>
        </div>

        {/* Terminal Illustration */}
        <div className="flex-1 w-full bg-[#e9ecdd] dark:bg-[#172b22] rounded-[14px] p-[20px] sm:p-[28px] relative overflow-hidden flex flex-col">
          <img
            src="/landing/terminal-backdrop-grid.svg"
            alt=""
            width={598}
            height={490}
            className="absolute left-0 top-0 pointer-events-none select-none opacity-90 dark:opacity-20"
          />
          <div className="relative z-10 w-full bg-[#12251d] border border-[#344b3e] rounded-[9px] overflow-hidden flex flex-col">
            <div className="bg-[#1a3026] px-[18px] py-[14px] flex items-center justify-between" style={MONO_STYLE}>
              <img src="/landing/terminal-controls.svg" alt="" width={33} height={7} className="block shrink-0" />
              <span className="text-[12px] leading-[18px] text-[#f4f8f1]">atlas — deployment</span>
              <span className="text-[11px] leading-[18px] text-[#aabeb0]">{release.tag}</span>
            </div>
            <div className="h-px w-full bg-[#344b3e]" />
            <div className="px-[21px] py-[23px] flex flex-col gap-[12px]" style={MONO_STYLE}>
              <div className="text-[14px] leading-[22px] text-[#c9f58e]">$ atlas</div>
              {TERMINAL_STAGES.map((stage) => {
                const resultColor =
                  stage.tone === "error"
                    ? "text-[#f2bc9d]"
                    : stage.tone === "success"
                      ? "text-[#c9f58e]"
                      : "text-[#aabeb0]";
                return (
                  <div key={stage.num} className="flex items-center justify-between gap-4 leading-[19px]">
                    <div className="flex items-center gap-[13px]">
                      <span className="text-[11px] text-[#aabeb0]">{stage.num}</span>
                      <span className="text-[13px] text-[#f4f8f1]">{stage.label}</span>
                    </div>
                    <span className={`text-[12px] ${resultColor}`}>{stage.result}</span>
                  </div>
                );
              })}
              <div className="h-px w-full bg-[#344b3e]" />
              <div className="text-[13px] leading-[20px] text-[#c9f58e] whitespace-pre">
                {"✓  Deployment verified"}
              </div>
            </div>
          </div>
          <div
            className="relative z-10 flex items-center justify-between pt-[13px] text-[10px] leading-[15px] tracking-[0.25px]"
            style={MONO_STYLE}
          >
            <span className="text-[#48594e] dark:text-[#aabeb0] whitespace-pre">{"FIG. 01  /  EXAMPLE RUN"}</span>
            <span className="text-[#18382a] dark:text-[#c9f58e]">LOCAL → CLOUD</span>
          </div>
        </div>
      </div>

      {/* Product facts strip */}
      <div className="w-full max-w-[1200px] flex flex-col">
        <div className="h-px w-full bg-[#cdd5c8] dark:bg-[#344b3e]" />
        <div className="w-full py-[19px] flex flex-wrap items-center justify-between gap-4">
          {PRODUCT_FACTS.map((item) => (
            <div key={item.category} className="flex items-center gap-[12px]">
              <span className="text-[10px] leading-[18px] tracking-[0.2px] text-[#48594e] dark:text-[#aabeb0]" style={MONO_STYLE}>
                {item.category}
              </span>
              <span className="font-medium text-[14px] leading-[20px] text-[#182720] dark:text-[#f4f8f1] inline-flex items-center gap-[7px]">
                {item.category === "RUNTIME" && (
                  <i className="devicon-go-original-wordmark colored text-[20px] leading-none" aria-hidden="true" />
                )}
                {item.fact}
              </span>
            </div>
          ))}
        </div>
        <div className="h-px w-full bg-[#cdd5c8] dark:bg-[#344b3e]" />
      </div>
    </section>
  );
}
