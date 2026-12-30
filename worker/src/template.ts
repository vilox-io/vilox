export interface TemplateRegion {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface TemplateMatchPoint {
  x: number;
  y: number;
}

export interface TemplateMatchBounds {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface TemplateMatchOptions {
  threshold?: number;
  region?: TemplateRegion;
  scale?: number;
  scales?: number[];
  nmsThreshold?: number;
  maxMatches?: number;
}

export interface TemplateMatch {
  score: number;
  scale: number;
  center: TemplateMatchPoint;
  bounds: TemplateMatchBounds;
}

export interface TemplateMatchResult {
  best: TemplateMatch | null;
  matches: TemplateMatch[];
}
