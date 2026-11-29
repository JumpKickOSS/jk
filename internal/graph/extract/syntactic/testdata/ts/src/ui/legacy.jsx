import { makeCart } from "../lib/cart";
const helpers = require("./helpers");

export class Legacy {
  count = 0;
  render() {
    const cart = makeCart("legacy");
    helpers.log(cart);
    return <Badge n={this.count} />;
  }
}

function Badge(props) {
  return <span>{props.n}</span>;
}
