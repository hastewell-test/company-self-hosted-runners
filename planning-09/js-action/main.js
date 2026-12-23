const fs = require('fs');
const job = process.env.GITHUB_JOB;
let content = '';
try { content = fs.readdirSync('.').join(' '); } catch (e) { content = 'error ' + e.code; }
console.log(`RESULT job=${job} tag=js-main cwd=${process.cwd()} real=${fs.realpathSync('.')} GITHUB_WORKSPACE=${process.env.GITHUB_WORKSPACE} content=[${content}]`);
fs.writeFileSync(`m-${job}-js`, 'written by the main step of the js action\n');
console.log(`RESULT job=${job} tag=js-main wrote m-${job}-js`);
