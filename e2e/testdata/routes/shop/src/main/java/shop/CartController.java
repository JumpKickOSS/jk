package shop;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RestController;

/** The shop's carts. */
@RestController
@RequestMapping("/shop/carts")
public class CartController {
    @GetMapping("/{id}")
    public String cart(@PathVariable String id) {
        return id;
    }

    @PostMapping
    public String create() {
        return "new";
    }
}
