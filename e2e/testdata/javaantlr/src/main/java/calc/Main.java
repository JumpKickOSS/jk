package calc;

import calc.parse.CalcBaseVisitor;
import calc.parse.CalcLexer;
import calc.parse.CalcParser;
import org.antlr.v4.runtime.CharStreams;
import org.antlr.v4.runtime.CommonTokenStream;

public final class Main {
    public static void main(String[] args) {
        String text = args.length == 0 ? "1 + 2 * 3" : String.join(" ", args);
        CalcParser parser = new CalcParser(new CommonTokenStream(new CalcLexer(CharStreams.fromString(text))));
        System.out.println(text + " = " + new Eval().visit(parser.expr()));
    }

    static final class Eval extends CalcBaseVisitor<Integer> {
        @Override
        public Integer visitInt(CalcParser.IntContext ctx) {
            return Integer.parseInt(ctx.INT().getText());
        }

        @Override
        public Integer visitParens(CalcParser.ParensContext ctx) {
            return visit(ctx.expr());
        }

        @Override
        public Integer visitMulDiv(CalcParser.MulDivContext ctx) {
            int a = visit(ctx.expr(0)), b = visit(ctx.expr(1));
            return ctx.op.getText().equals("*") ? a * b : a / b;
        }

        @Override
        public Integer visitAddSub(CalcParser.AddSubContext ctx) {
            int a = visit(ctx.expr(0)), b = visit(ctx.expr(1));
            return ctx.op.getText().equals("+") ? a + b : a - b;
        }
    }
}
