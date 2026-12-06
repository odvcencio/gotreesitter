import mod from './gotreesitter.cjs';

export const {
  Client,
  ServeError,
  executablePath,
  queryBatch,
  parse,
  query,
  highlight,
  tags,
  outline,
  grep,
  languages,
} = mod;

export default mod;
