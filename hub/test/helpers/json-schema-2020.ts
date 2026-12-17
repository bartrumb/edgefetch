/**
 * Minimal, dependency-free JSON Schema Draft 2020-12 validator covering every keyword
 * emitted by `docs/adapters/adapter.schema.json` (`$ref`, `type`, `const`, `enum`,
 * `required`, `properties`, `additionalProperties`, `minProperties`, `maxProperties`,
 * `items`, `minItems`, `maxItems`, `minLength`, `maxLength`, `minimum`, `maximum`,
 * `pattern`, `allOf`, `anyOf`, `oneOf`, `not`, `if`/`then`/`else`, `dependentRequired`).
 */

export interface SchemaValidationResult {
  valid: boolean;
  errors: string[];
}

function resolveRef(rootSchema: Record<string, any>, ref: string): Record<string, any> {
  if (!ref.startsWith('#/')) {
    throw new Error(`Unsupported external $ref: ${ref}`);
  }
  const parts = ref
    .slice(2)
    .split('/')
    .map((p) => p.replace(/~1/g, '/').replace(/~0/g, '~'));
  let cur: any = rootSchema;
  for (const part of parts) {
    if (cur == null || typeof cur !== 'object' || !(part in cur)) {
      throw new Error(`Unresolved JSON Schema $ref: ${ref}`);
    }
    cur = cur[part];
  }
  return cur as Record<string, any>;
}

function matchesType(value: unknown, expectedType: string): boolean {
  switch (expectedType) {
    case 'null':
      return value === null;
    case 'boolean':
      return typeof value === 'boolean';
    case 'string':
      return typeof value === 'string';
    case 'number':
      return typeof value === 'number' && Number.isFinite(value);
    case 'integer':
      return typeof value === 'number' && Number.isInteger(value);
    case 'array':
      return Array.isArray(value);
    case 'object':
      return typeof value === 'object' && value !== null && !Array.isArray(value);
    default:
      throw new Error(`Unknown JSON Schema type "${expectedType}"`);
  }
}

function deepJsonEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== typeof b || a === null || b === null) return false;
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!deepJsonEqual(a[i], b[i])) return false;
    }
    return true;
  }
  if (typeof a === 'object' && typeof b === 'object') {
    const ka = Object.keys(a as Record<string, unknown>);
    const kb = Object.keys(b as Record<string, unknown>);
    if (ka.length !== kb.length) return false;
    for (const k of ka) {
      if (!Object.prototype.hasOwnProperty.call(b, k)) return false;
      if (!deepJsonEqual((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k])) return false;
    }
    return true;
  }
  return false;
}

const regexCache = new Map<string, RegExp>();
function getCachedRegex(pattern: string): RegExp {
  let rx = regexCache.get(pattern);
  if (!rx) {
    rx = new RegExp(pattern, 'u');
    regexCache.set(pattern, rx);
  }
  return rx;
}

export function validateAgainstJsonSchema(
  rootSchema: Record<string, any>,
  value: unknown,
  subSchema: Record<string, any> | boolean = rootSchema,
  path = '$',
): SchemaValidationResult {
  const errors: string[] = [];
  validateNode(rootSchema, subSchema, value, path, errors);
  return { valid: errors.length === 0, errors };
}

function validateNode(
  rootSchema: Record<string, any>,
  schema: Record<string, any> | boolean,
  value: unknown,
  path: string,
  errors: string[],
): void {
  if (typeof schema === 'boolean') {
    if (!schema) errors.push(`${path}: rejected by false schema`);
    return;
  }
  if (!schema || typeof schema !== 'object') return;

  if (typeof schema.$ref === 'string') {
    const target = resolveRef(rootSchema, schema.$ref);
    validateNode(rootSchema, target, value, path, errors);
  }

  if (schema.type !== undefined) {
    const types = Array.isArray(schema.type) ? schema.type : [schema.type];
    if (!types.some((t) => matchesType(value, t))) {
      errors.push(`${path}: expected type ${types.join('|')}, got ${Array.isArray(value) ? 'array' : value === null ? 'null' : typeof value}`);
      return;
    }
  }

  if (schema.const !== undefined && !deepJsonEqual(value, schema.const)) {
    errors.push(`${path}: expected const ${JSON.stringify(schema.const)}`);
  }

  if (Array.isArray(schema.enum) && !schema.enum.some((item: unknown) => deepJsonEqual(value, item))) {
    errors.push(`${path}: value ${JSON.stringify(value)} not in enum`);
  }

  if (typeof value === 'string') {
    const runeLen = [...value].length;
    if (typeof schema.minLength === 'number' && runeLen < schema.minLength) {
      errors.push(`${path}: string length ${runeLen} < minLength ${schema.minLength}`);
    }
    if (typeof schema.maxLength === 'number' && runeLen > schema.maxLength) {
      errors.push(`${path}: string length ${runeLen} > maxLength ${schema.maxLength}`);
    }
    if (typeof schema.pattern === 'string' && !getCachedRegex(schema.pattern).test(value)) {
      errors.push(`${path}: string does not match pattern ${schema.pattern}`);
    }
  }

  if (typeof value === 'number') {
    if (typeof schema.minimum === 'number' && value < schema.minimum) {
      errors.push(`${path}: ${value} < minimum ${schema.minimum}`);
    }
    if (typeof schema.maximum === 'number' && value > schema.maximum) {
      errors.push(`${path}: ${value} > maximum ${schema.maximum}`);
    }
  }

  if (Array.isArray(value)) {
    if (typeof schema.minItems === 'number' && value.length < schema.minItems) {
      errors.push(`${path}: array length ${value.length} < minItems ${schema.minItems}`);
    }
    if (typeof schema.maxItems === 'number' && value.length > schema.maxItems) {
      errors.push(`${path}: array length ${value.length} > maxItems ${schema.maxItems}`);
    }
    if (schema.items !== undefined) {
      for (let i = 0; i < value.length; i++) {
        validateNode(rootSchema, schema.items, value[i], `${path}[${i}]`, errors);
      }
    }
    // `contains` (+ minContains / maxContains, default 1 / unbounded), used by the shared route spec rules (P35).
    if (schema.contains !== undefined) {
      let matched = 0;
      for (const item of value) {
        const subErrs: string[] = [];
        validateNode(rootSchema, schema.contains, item, path, subErrs);
        if (subErrs.length === 0) matched++;
      }
      const minC = typeof schema.minContains === 'number' ? schema.minContains : 1;
      if (matched < minC) {
        errors.push(`${path}: ${matched} items match 'contains' < minContains ${minC}`);
      }
      if (typeof schema.maxContains === 'number' && matched > schema.maxContains) {
        errors.push(`${path}: ${matched} items match 'contains' > maxContains ${schema.maxContains}`);
      }
    }
  }

  if (typeof value === 'object' && value !== null && !Array.isArray(value)) {
    const obj = value as Record<string, unknown>;
    const keys = Object.keys(obj);
    if (typeof schema.minProperties === 'number' && keys.length < schema.minProperties) {
      errors.push(`${path}: object has ${keys.length} properties < minProperties ${schema.minProperties}`);
    }
    if (typeof schema.maxProperties === 'number' && keys.length > schema.maxProperties) {
      errors.push(`${path}: object has ${keys.length} properties > maxProperties ${schema.maxProperties}`);
    }
    if (Array.isArray(schema.required)) {
      for (const reqKey of schema.required) {
        if (!Object.prototype.hasOwnProperty.call(obj, reqKey) || obj[reqKey] === undefined) {
          errors.push(`${path}: missing required property "${reqKey}"`);
        }
      }
    }
    if (schema.dependentRequired && typeof schema.dependentRequired === 'object') {
      for (const [prop, deps] of Object.entries(schema.dependentRequired as Record<string, string[]>)) {
        if (Object.prototype.hasOwnProperty.call(obj, prop) && obj[prop] !== undefined) {
          for (const dep of deps) {
            if (!Object.prototype.hasOwnProperty.call(obj, dep) || obj[dep] === undefined) {
              errors.push(`${path}: property "${prop}" requires "${dep}"`);
            }
          }
        }
      }
    }
    const props = (schema.properties ?? {}) as Record<string, any>;
    for (const k of keys) {
      if (Object.prototype.hasOwnProperty.call(props, k)) {
        validateNode(rootSchema, props[k], obj[k], `${path}.${k}`, errors);
      } else if (schema.additionalProperties !== undefined) {
        if (schema.additionalProperties === false) {
          errors.push(`${path}: unknown additional property "${k}"`);
        } else {
          validateNode(rootSchema, schema.additionalProperties, obj[k], `${path}.${k}`, errors);
        }
      }
    }
  }

  if (Array.isArray(schema.allOf)) {
    for (let i = 0; i < schema.allOf.length; i++) {
      validateNode(rootSchema, schema.allOf[i], value, path, errors);
    }
  }

  if (Array.isArray(schema.anyOf)) {
    const anyPass = schema.anyOf.some((branch: any) => {
      const subErrs: string[] = [];
      validateNode(rootSchema, branch, value, path, subErrs);
      return subErrs.length === 0;
    });
    if (!anyPass) {
      errors.push(`${path}: did not match any branch in anyOf`);
    }
  }

  if (Array.isArray(schema.oneOf)) {
    let matches = 0;
    for (const branch of schema.oneOf) {
      const subErrs: string[] = [];
      validateNode(rootSchema, branch, value, path, subErrs);
      if (subErrs.length === 0) matches++;
    }
    if (matches !== 1) {
      errors.push(`${path}: matched ${matches} branches in oneOf (expected 1)`);
    }
  }

  if (schema.not !== undefined) {
    const subErrs: string[] = [];
    validateNode(rootSchema, schema.not, value, path, subErrs);
    if (subErrs.length === 0) {
      errors.push(`${path}: matched forbidden 'not' schema`);
    }
  }

  if (schema.if !== undefined) {
    const condErrs: string[] = [];
    validateNode(rootSchema, schema.if, value, path, condErrs);
    if (condErrs.length === 0) {
      if (schema.then !== undefined) {
        validateNode(rootSchema, schema.then, value, path, errors);
      }
    } else if (schema.else !== undefined) {
      validateNode(rootSchema, schema.else, value, path, errors);
    }
  }
}
