import { MONO_STYLE, PIPELINE_STAGES } from "./landingData";

interface PipelineStepsProps {
  isArriving: boolean;
}

export function PipelineSteps({ isArriving }: PipelineStepsProps) {
  return (
    <section
      id="how-it-works"
      className={`w-full flex flex-col items-center gap-[36px] px-6 md:px-[48px] py-[88px] scroll-mt-4 ${
        isArriving ? "atlas-section-arrive" : ""
      }`}
    >
      <div className="w-full max-w-[1200px] flex flex-col items-start gap-[11px]">
        <span
          className="text-[12px] leading-[18px] tracking-[0.5px] text-[#18382a] dark:text-[#c9f58e] whitespace-pre"
          style={MONO_STYLE}
        >
          {"01  /  THE DEPLOYMENT PIPELINE"}
        </span>
        <h2 className="font-semibold text-[36px] md:text-[48px] leading-[1.12] md:leading-[54px] tracking-[-1.6px] md:tracking-[-2.2px] text-[#182720] dark:text-[#f4f8f1]">
          From project to production.
        </h2>
        <p className="text-[17px] leading-[27px] text-[#48594e] dark:text-[#aabeb0]">
          A deterministic pipeline with one bounded AI step, only when a build needs repair.
        </p>
      </div>

      <div className="w-full max-w-[1200px] grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-5 gap-[16px]">
        {PIPELINE_STAGES.map((stage) => (
          <div
            key={stage.num}
            className={`rounded-[8px] border flex flex-col transition-colors ${
              stage.highlighted
                ? "bg-[#e8eddf] dark:bg-[#1a3026] border-[#abbe9f] dark:border-[#4b6f59]"
                : "bg-[#f3f4ec] dark:bg-[#12251d] border-[#cdd5c8] dark:border-[#344b3e]"
            }`}
          >
            <div className="px-[17px] pt-[19px] pb-[21px] flex flex-col gap-[12px]">
              <div className="flex items-center justify-between leading-[19px]">
                <span className="text-[12px] text-[#18382a] dark:text-[#c9f58e]" style={MONO_STYLE}>
                  {stage.num}
                </span>
                <span
                  className={`font-medium text-[16px] ${
                    stage.marker === "✓"
                      ? "text-[#18382a] dark:text-[#c9f58e]"
                      : "text-[#48594e] dark:text-[#aabeb0]"
                  }`}
                >
                  {stage.marker}
                </span>
              </div>
              <div
                className={`h-px w-full ${
                  stage.highlighted ? "bg-[#b7c9ab] dark:bg-[#4b6f59]" : "bg-[#cdd5c8] dark:bg-[#344b3e]"
                }`}
              />
              <h3 className="font-semibold text-[17px] leading-[23px] tracking-[-0.32px] text-[#182720] dark:text-[#f4f8f1]">
                {stage.title}
              </h3>
              <p className="text-[15px] leading-[23px] text-[#48594e] dark:text-[#aabeb0]">{stage.description}</p>
            </div>
          </div>
        ))}
      </div>
    </section>
  );
}
