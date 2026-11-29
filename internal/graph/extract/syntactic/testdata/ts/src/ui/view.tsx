import { Cart, makeCart } from "../lib/cart.js";

export function CartView(props: { cart: Cart }) {
  const c = props.cart ?? makeCart("anon");
  return (
    <Panel title={c.owner}>
      <div>{c.total()}</div>
      <Row />
    </Panel>
  );
}

function Panel({ title, children }: { title: string; children?: unknown }) {
  return <section>{title}{children}</section>;
}

const Row = () => <hr />;
