/**
 * regent's mark: a machine (the frame) with a smaller one inside it. Drawn once
 * for the header, the docs layout and the social cards. Single colour; each
 * place fills it with its own text colour.
 */
export const logo = {
  /** The drawing's box; callers size it by height and keep the ratio. */
  width: 24,
  height: 24,
  // The frame's inner square runs the other way round, so it cuts a hole.
  paths: ["M0 0H24V24H0Z M3 3V21H21V3Z", "M11 11H18V18H11Z"],
};
