// The reason a computer analysis failed, as the volunteer's analyzer gave
// it: what went wrong for the players first, then, after a "Details: "
// paragraph, the failed turn's position and error, for whoever reproduces
// it. A reason without details is shown whole.

const detailsMark = "\n\nDetails: ";

export const AnalysisFailedReason = (props: { reason: string }) => {
  const at = props.reason.indexOf(detailsMark);
  const why = at < 0 ? props.reason : props.reason.slice(0, at);
  const details = at < 0 ? "" : props.reason.slice(at + detailsMark.length);
  return (
    <div className="readable-text-color">
      <p style={{ whiteSpace: "pre-line" }}>{why}</p>
      {details && (
        <details>
          <summary>Details</summary>
          <p style={{ overflowWrap: "anywhere" }}>{details}</p>
        </details>
      )}
    </div>
  );
};
