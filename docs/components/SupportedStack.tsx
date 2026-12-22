import { CODING_AGENTS, MONO_STYLE, STACK_CATEGORIES } from "./landingData";

interface SupportedStackProps {
  isArriving: boolean;
}

export function SupportedStack({ isArriving }: SupportedStackProps) {
  return (
    <section
      id="supported-stack"
      className={`w-full flex flex-col items-center gap-[36px] px-6 md:px-[48px] py-[88px] scroll-mt-4 ${
        isArriving ? "atlas-section-arrive" : ""
      }`}
    >
      <div className="w-full max-w-[1200px] flex flex-col items-start gap-[11px]">
        <span
          className="text-[12px] leading-[18px] tracking-[0.5px] text-[#18382a] dark:text-[#c9f58e] whitespace-pre"
          style={MONO_STYLE}
        >
          {"03  /  SUPPORTED STACK"}
        </span>
        <h2 className="font-semibold text-[36px] md:text-[48px] leading-[1.12] md:leading-[54px] tracking-[-1.6px] md:tracking-[-2.2px] text-[#182720] dark:text-[#f4f8f1]">
          Works with your stack.
        </h2>
        <p className="text-[17px] leading-[27px] text-[#48594e] dark:text-[#aabeb0]">
          Atlas detects common frameworks and package managers, including monorepo workspaces.
        </p>
      </div>

      <div className="w-full max-w-[1200px] grid grid-cols-1 md:grid-cols-3 gap-[16px]">
        {STACK_CATEGORIES.map((category) => (
          <div
            key={category.title}
            className="bg-[#f3f4ec] dark:bg-[#12251d] border border-[#cdd5c8] dark:border-[#344b3e] rounded-[8px] px-[20px] py-[21px] flex flex-col gap-[17px]"
          >
            <div className="flex items-center gap-[9px]">
              <img
                src={category.icon}
                alt=""
                width={19}
                height={19}
                className="block shrink-0 dark:brightness-0 dark:invert"
              />
              <h3 className="font-semibold text-[17px] leading-[23px] tracking-[-0.25px] text-[#182720] dark:text-[#f4f8f1]">
                {category.title}
              </h3>
            </div>
            <div className="flex flex-wrap gap-[6px]">
              {category.items.map((tech) => (
                <span
                  key={tech}
                  className="bg-[#f9f8f2] dark:bg-[#1a3026] border border-[#cdd5c8] dark:border-[#344b3e] rounded-[4px] px-[9px] py-[4px] text-[12px] leading-[18px] text-[#18382a] dark:text-[#f4f8f1] inline-flex items-center gap-[6px]"
                  style={MONO_STYLE}
                >
                  {tech}
                </span>
              ))}
            </div>
          </div>
        ))}
      </div>
      <div className="w-full max-w-[1200px] bg-[#f3f4ec] dark:bg-[#12251d] border border-[#cdd5c8] dark:border-[#344b3e] rounded-[8px] px-[20px] py-[18px] flex flex-col md:flex-row md:items-center md:justify-between gap-[14px]">
        <div className="flex flex-col gap-[3px]">
          <h3 className="font-semibold text-[17px] leading-[23px] tracking-[-0.25px] text-[#182720] dark:text-[#f4f8f1]">
            Coding agents
          </h3>
          <p className="text-[13px] leading-[20px] text-[#48594e] dark:text-[#aabeb0]">
            Zero-API-key local diagnosis via <code style={MONO_STYLE}>--agent</code> in read-only plan mode.
          </p>
        </div>
        <div className="flex flex-wrap gap-[8px]">
          {CODING_AGENTS.map((agent) => (
            <span
              key={agent.name}
              className="bg-[#f9f8f2] dark:bg-[#1a3026] border border-[#cdd5c8] dark:border-[#344b3e] rounded-[4px] px-[10px] py-[5px] text-[12px] leading-[18px] text-[#18382a] dark:text-[#f4f8f1] inline-flex items-center gap-[7px]"
              style={MONO_STYLE}
            >
              <i className={`${agent.iconClass} text-[15px] leading-none`} aria-hidden="true" />
              {agent.name}
            </span>
          ))}
        </div>
      </div>
    </section>
  );
}
