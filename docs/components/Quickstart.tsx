import { useState } from "react";
import { INSTALL_COMMAND, MONO_STYLE } from "./landingData";

interface QuickstartProps {
  isArriving: boolean;
}

export function Quickstart({ isArriving }: QuickstartProps) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(INSTALL_COMMAND);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // Clipboard API unavailable
    }
  };

  return (
    <section
      id="quickstart"
      className={`w-full bg-[#e8eddf] dark:bg-[#172b22] flex flex-col items-center px-6 md:px-[48px] py-[64px] scroll-mt-4 ${
        isArriving ? "atlas-section-arrive" : ""
      }`}
    >
      <div className="w-full max-w-[1200px] flex flex-col lg:flex-row items-start lg:items-center gap-8 lg:gap-[64px]">
        <div className="flex-1 flex flex-col items-start gap-[12px] max-w-[450px]">
          <span
            className="text-[12px] leading-[18px] tracking-[0.5px] text-[#18382a] dark:text-[#c9f58e] whitespace-pre"
            style={MONO_STYLE}
          >
            {"04  /  QUICKSTART"}
          </span>
          <h2 className="font-semibold text-[36px] md:text-[48px] leading-[1.12] md:leading-[54px] tracking-[-1.6px] md:tracking-[-2.2px] text-[#182720] dark:text-[#f4f8f1]">
            Install Atlas.
          </h2>
          <p className="text-[17px] leading-[27px] text-[#48594e] dark:text-[#aabeb0]">
            Install on macOS or Linux, then run Atlas from your project directory.
          </p>
        </div>

        <div className="flex-1 w-full flex flex-col gap-[11px]">
          <div className="w-full bg-[#12251d] border border-transparent dark:border-[#344b3e] rounded-[8px] overflow-hidden flex flex-col">
            <div className="bg-[#1a3026] px-[18px] py-[12px] flex items-center justify-between" style={MONO_STYLE}>
              <span className="text-[12px] leading-[17px] text-[#f4f8f1]">macOS / Linux</span>
              <span className="text-[10px] leading-[17px] tracking-[0.35px] text-[#c9f58e]">SHELL</span>
            </div>
            <div className="h-px w-full bg-[#344b3e]" />
            <div className="px-[18px] py-[16px] flex items-center gap-[12px]" style={MONO_STYLE}>
              <span className="text-[14px] leading-[22px] text-[#c9f58e] shrink-0">$</span>
              <code className="flex-1 text-[13px] sm:text-[14px] leading-[22px] text-[#f4f8f1] break-all">
                {INSTALL_COMMAND}
              </code>
              <button
                type="button"
                onClick={handleCopy}
                aria-label="Copy install command"
                title={copied ? "Copied!" : "Copy install command"}
                className="bg-[#223a2d] hover:bg-[#2c4a3a] transition-colors p-[7px] rounded-[5px] shrink-0 cursor-pointer"
              >
                {copied ? (
                  <span className="text-[11px] leading-[16px] text-[#c9f58e] px-1">✓</span>
                ) : (
                  <img src="/landing/copy-glyph.svg" alt="" width={16} height={16} className="block shrink-0" />
                )}
              </button>
            </div>
          </div>
          <a
            href="/docs/getting-started"
            className="font-medium text-[14px] leading-[22px] text-[#18382a] dark:text-[#c9f58e] hover:underline"
          >
            For Windows and Go install, see the GitHub instructions ↗
          </a>
        </div>
      </div>
    </section>
  );
}
